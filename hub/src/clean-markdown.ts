/** Stored Markdown as it may be shown: cleaned by Go once, then kept in memory for the next page of the same document. */
import { sha256Hex } from './bytes';
import { type Checkpoint, fitOneCall } from './markdown-checks';
import { SizeCappedCache } from './size-capped-cache';
import { sanitizeStorageUserId } from './storage';
import { callCoreWasmRaw } from './wasm-bridge';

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
  const { text, byteLength, checkpoints } = callCoreWasmRaw<{ text: string; byteLength: number; checkpoints: Checkpoint[] }>(
    'clean_stored_markdown',
    { cleaned: doc.cleaned },
    raw,
  );
  const clean: CleanMarkdown = {
    rawSha256,
    text,
    byteLength,
    checkpoints,
    sourceTruncated: raw.length < stored.length,
  };
  pool?.set(doc.key, clean, text.length);
  return clean;
}
