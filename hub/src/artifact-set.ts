/**
 * R2 side of artifact sets: a large download a node stored as many gzip blocks plus one index, read as one artifact
 * with the ID `set:<sha256>`. The format, its checks and all paging and search decisions are Go (`internal/artifactset`
 * and `internal/artifactsearch`, via WASM); this file only moves and verifies R2 objects.
 *
 * Sets live in their own key namespace, written only after the hub accepted the index of a running job. An ordinary
 * artifact therefore can never be read as a set, whatever its content. A private set sits under its user's prefix, and
 * its blocks are only ever looked up next to the index, so an index ID opens nothing the caller could not open.
 */
import type { ArtifactRetention } from './storage';
import { isValidSha256Hex, r2ArtifactKey, readVerifiedObject, sanitizeStorageUserId } from './storage';
import { callCoreWasmRaw } from './wasm-bridge';

/** Most text in one set and in one block, and the index size cap (Go `artifactset.MaxBytes`, `MaxBlockBytes`, `MaxIndexBytes`). */
export const MAX_ARTIFACT_SET_BYTES = 256 << 20;
export const MAX_ARTIFACT_SET_BLOCK_BYTES = 1 << 20;
export const MAX_ARTIFACT_SET_INDEX_BYTES = 128 << 10;
/** Blocks fetched ahead of the one a search is reading. */
const SEARCH_READ_AHEAD = 2;

export type ArtifactSetPartKind = 'set-block' | 'set-index';

export interface ArtifactSetBlock {
  blob: string;
  content: string;
  bytes: number;
  chars: number;
  lines: number;
}

export interface ArtifactSetSummary {
  id: string;
  contentType?: string;
  contentSha256: string;
  bytes: number;
  chars: number;
  lines: number;
  blocks: number;
  retention?: ArtifactRetention;
}

type SetFailure = { ok: false; status: number; via?: 'hub'; error: string; message?: string };

const NOT_FOUND: SetFailure = {
  ok: false,
  status: 404,
  via: 'hub',
  error: 'artifact_not_found',
  message: 'Artifact was not found or has expired.',
};

/** The index hash of a `set:` ID, or null for any other ID. An invalid hash gives ''. */
export function artifactSetSha(id: string): string | null {
  if (!id.startsWith('set:')) return null;
  const sha = id.slice(4);
  return isValidSha256Hex(sha) ? sha : '';
}

/** R2 key of one part. `userId` is set for a private set; the prefix keeps the bucket's `tmp/` and `raw/` expiry rules. */
export function r2SetPartKey(kind: ArtifactSetPartKind, retention: ArtifactRetention, blobSha256: string, userId?: string): string {
  if (kind === 'set-block' && userId === undefined) return r2ArtifactKey(retention, blobSha256);
  const prefix = retention === 'stored' ? 'raw' : 'tmp';
  const owner = userId === undefined ? '' : `private/${sanitizeStorageUserId(userId)}/`;
  return `${prefix}/${owner}${kind === 'set-block' ? 'sha256' : 'sets'}/${blobSha256.slice(0, 2)}/${blobSha256}.gz`;
}

/** Checks an index a node uploaded and describes it for the fetch result. */
export function checkArtifactSetIndex(
  indexJson: string,
  sha: string,
  retention: ArtifactRetention,
): { ok: true; summary: ArtifactSetSummary; blocks: ArtifactSetBlock[] } | SetFailure {
  return callCoreWasmRaw('artifact_set_check', { sha, retention }, indexJson);
}

export interface ArtifactSetLookup {
  bucket: R2Bucket;
  sha: string;
  retention?: ArtifactRetention;
  /** The caller's own private sets are looked up first. */
  userId?: string;
  /** Never look at public sets. */
  privateOnly: boolean;
}

interface FoundSet {
  ok: true;
  indexJson: string;
  retention: ArtifactRetention;
  readBlock: (b: ArtifactSetBlock) => Promise<{ ok: true; text: string } | SetFailure>;
}

async function findSet(p: ArtifactSetLookup): Promise<FoundSet | SetFailure> {
  const order: ArtifactRetention[] = p.retention === 'stored' ? ['stored', 'transient'] : ['transient', 'stored'];
  const scopes: Array<string | undefined> = [...(p.userId ? [p.userId] : []), ...(p.privateOnly ? [] : [undefined])];
  for (const owner of scopes) {
    for (const retention of order) {
      const obj = await p.bucket.get(r2SetPartKey('set-index', retention, p.sha, owner));
      if (!obj) continue;
      const index = await readVerifiedObject(obj, undefined, MAX_ARTIFACT_SET_INDEX_BYTES);
      if (!index.ok) return { ...index, via: 'hub' };
      return {
        ok: true,
        indexJson: new TextDecoder().decode(index.bytes),
        retention,
        readBlock: async (b) => {
          const part = await p.bucket.get(r2SetPartKey('set-block', retention, b.blob, owner));
          if (!part) return NOT_FOUND;
          const read = await readVerifiedObject(part, b.content, b.bytes);
          if (!read.ok) return { ...read, via: 'hub' };
          // A leading byte order mark is part of the text; offsets count it.
          const text = new TextDecoder('utf-8', { ignoreBOM: true }).decode(read.bytes);
          return read.bytes.byteLength === b.bytes && text.length === b.chars
            ? { ok: true, text }
            : { ok: false, status: 422, via: 'hub', error: 'content_hash_mismatch' };
        },
      };
    }
  }
  return NOT_FOUND;
}

/** The text around `[offset, offset + limit)`: whole blocks, starting at `base` in the document. */
export async function readArtifactSetText(p: ArtifactSetLookup & { offset: number; limit: number }): Promise<
  | { ok: true; text: string; base: number; totalChars: number; totalBytes: number; contentSha256: string; retention: ArtifactRetention }
  | SetFailure
> {
  const set = await findSet(p);
  if (!set.ok) return set;
  const plan = callCoreWasmRaw<
    | { ok: true; totalChars: number; totalBytes: number; contentSha256: string; offset: number; blocks: ArtifactSetBlock[] }
    | SetFailure
  >('artifact_set_page', { offset: p.offset, limit: p.limit }, set.indexJson);
  if (!plan.ok) return plan;
  const parts = await Promise.all(plan.blocks.map(set.readBlock));
  let text = '';
  for (const part of parts) {
    if (!part.ok) return part;
    text += part.text;
  }
  const { totalChars, totalBytes, contentSha256 } = plan;
  return { ok: true, text, base: plan.offset, totalChars, totalBytes, contentSha256, retention: set.retention };
}

/** Runs the Go scanner over a set from the block its cursor points into, holding at most `SEARCH_READ_AHEAD + 1` blocks. */
export async function scanArtifactSet(
  p: ArtifactSetLookup & { args: Record<string, unknown>; scope: string },
): Promise<{ ok: true; state: unknown; totalChars: number } | SetFailure> {
  const set = await findSet(p);
  if (!set.ok) return set;
  const start = callCoreWasmRaw<{ ok: true; state: unknown; totalChars: number; blocks: ArtifactSetBlock[] } | SetFailure>(
    'artifact_set_search_start',
    { args: p.args, scope: p.scope },
    set.indexJson,
  );
  if (!start.ok) return start;
  let { state } = start;
  const ahead: Array<ReturnType<FoundSet['readBlock']>> = [];
  for (let i = 0, done = false; !done && i < start.blocks.length; i++) {
    while (ahead.length <= SEARCH_READ_AHEAD && i + ahead.length < start.blocks.length) {
      const next = set.readBlock(start.blocks[i + ahead.length]!);
      next.catch(() => undefined); // a block read ahead may never be awaited
      ahead.push(next);
    }
    const block = await ahead.shift()!;
    if (!block.ok) return block;
    const fed = callCoreWasmRaw<{ ok: true; state: unknown; done: boolean } | SetFailure>(
      'artifact_search_feed',
      { state, final: i === start.blocks.length - 1 },
      block.text,
    );
    if (!fed.ok) return fed;
    ({ state, done } = fed);
  }
  return { ok: true, state, totalChars: start.totalChars };
}
