/** Stored Markdown as it may be shown: cleaned by Go once, then kept in memory for the next page of the same document. */
import { sha256Hex } from './bytes';
import { type Checkpoint, checkpointsOf, cleanDocument, fitOneCall, stripInvisible } from './markdown-checks';
import { SizeCappedCache } from './size-capped-cache';
import { sanitizeStorageUserId } from './storage';

export interface CleanMarkdown {
  rawSha256: string;
  text: string;
  byteLength: number;
  checkpoints: Checkpoint[];
  /** The document is larger than one call to Go, and `text` is the start of it. */
  sourceTruncated: boolean;
}

type Pool = SizeCappedCache<CleanMarkdown>;
/** Private documents have a pool per user, so that no user can push out the documents of another or the public ones. */
const publicPool: Pool = new SizeCappedCache(32, 16 << 20);
const userPools = new SizeCappedCache<Pool>(64);

function poolOf(userId: string | undefined, isPrivate: boolean): Pool | null {
  if (!isPrivate) return publicPool;
  if (!userId?.trim()) return null;
  const key = sanitizeStorageUserId(userId);
  let pool = userPools.get(key);
  if (!pool) userPools.set(key, (pool = new SizeCappedCache(4, 4 << 20)));
  return pool;
}

/** `cleaned` says that this version of the pipeline wrote the bytes, so they need less work. */
export async function cleanMarkdown(
  bytes: Uint8Array,
  doc: { key: string; cleaned: boolean; userId: string | undefined; isPrivate: boolean },
): Promise<CleanMarkdown> {
  const rawSha256 = await sha256Hex(bytes);
  const pool = poolOf(doc.userId, doc.isPrivate);
  const hit = pool?.get(doc.key);
  if (hit?.rawSha256 === rawSha256) return hit;

  const stored = new TextDecoder().decode(bytes);
  const raw = fitOneCall(stored);
  let text = doc.cleaned ? stripInvisible(raw.replace(/\0/g, '')).replace(/\r\n?/g, '\n') : raw;
  if (!doc.cleaned || text.includes('```') || text.includes('~~~')) text = cleanDocument(text);
  const clean: CleanMarkdown = {
    rawSha256,
    text,
    byteLength: new TextEncoder().encode(text).byteLength,
    checkpoints: checkpointsOf(text),
    sourceTruncated: raw.length < stored.length,
  };
  pool?.set(doc.key, clean, text.length);
  return clean;
}
