/** Stores and bounds the screenshots a browser node returns. */

import { MAX_ARTIFACT_CONTENT_BYTES, writeArtifactToR2 } from '../storage';

export async function storeScreenshotArtifactIfEnabled(params: {
  screenshotBase64: string;
  bucket?: R2Bucket;
  userId: string;
  privateOnly: boolean;
}): Promise<{ screenshotArtifactId: string; screenshotMimeType: 'image/png'; screenshotBytes: number } | undefined> {
  const { screenshotBase64, bucket, userId, privateOnly } = params;
  if (!bucket || !screenshotBase64) return undefined;
  const trimmed = screenshotBase64.trim();
  if (!trimmed || trimmed.length > Math.ceil((MAX_ARTIFACT_CONTENT_BYTES * 4) / 3) + 16) {
    return undefined;
  }
  try {
    const bin = atob(trimmed);
    if (bin.length === 0 || bin.length > MAX_ARTIFACT_CONTENT_BYTES) return undefined;
    const pngBytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) {
      pngBytes[i] = bin.charCodeAt(i);
    }
    const stored = await writeArtifactToR2({
      bucket,
      rawBytes: pngBytes,
      retention: 'transient',
      userId,
      privateOnly,
    });
    return {
      screenshotArtifactId: stored.blobSha256,
      screenshotMimeType: 'image/png',
      screenshotBytes: pngBytes.byteLength,
    };
  } catch {
    return undefined;
  }
}

/** Stores the screenshots in a node's answer, which has no storage of its own, and adds their references to the answer. */
export async function storeNodeScreenshots(
  body: Record<string, unknown>,
  owner: { bucket: R2Bucket; userId: string; isPrivate: boolean },
): Promise<void> {
  const { bucket, userId, isPrivate } = owner;
  if (typeof body.screenshotBase64 === 'string') {
    Object.assign(body, await storeScreenshotArtifactIfEnabled({ screenshotBase64: body.screenshotBase64, bucket, userId, privateOnly: isPrivate }));
  }
  if (Array.isArray(body.actionScreenshots)) {
    const shots = body.actionScreenshots.filter((s): s is string => typeof s === 'string');
    const refs = await storeActionScreenshotArtifacts({ shots, bucket, userId });
    if (refs) body.actionScreenshotArtifacts = refs;
  }
}

function sniffScreenshotMimeType(bytes: Uint8Array): 'image/png' | 'image/jpeg' {
  return bytes.length >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff ? 'image/jpeg' : 'image/png';
}

/**
 * Stores each per-action screenshot (PNG, or JPEG for annotated `observe` captures) as a transient private R2 artifact,
 * like `screenshotBase64`, so MCP can return refs instead of megabytes of inline base64. The refs keep the order of
 * `shots`; when any one fails to store, no refs are returned and callers keep the inline screenshots.
 */
export async function storeActionScreenshotArtifacts(params: {
  shots: string[];
  bucket?: R2Bucket;
  userId: string;
}): Promise<Array<{ artifactId: string; mimeType: 'image/png' | 'image/jpeg'; bytes: number }> | undefined> {
  const { shots, bucket, userId } = params;
  if (!bucket || shots.length === 0) return undefined;
  const refs: Array<{ artifactId: string; mimeType: 'image/png' | 'image/jpeg'; bytes: number }> = [];
  for (const shot of shots) {
    const trimmed = shot.trim();
    if (!trimmed || trimmed.length > Math.ceil((MAX_ARTIFACT_CONTENT_BYTES * 4) / 3) + 16) return undefined;
    try {
      const bin = atob(trimmed);
      if (bin.length === 0 || bin.length > MAX_ARTIFACT_CONTENT_BYTES) return undefined;
      const imgBytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) {
        imgBytes[i] = bin.charCodeAt(i);
      }
      const stored = await writeArtifactToR2({ bucket, rawBytes: imgBytes, retention: 'transient', userId, privateOnly: true });
      refs.push({ artifactId: stored.blobSha256, mimeType: sniffScreenshotMimeType(imgBytes), bytes: imgBytes.byteLength });
    } catch {
      return undefined;
    }
  }
  return refs;
}

const MAX_ACTION_SCREENSHOTS = 16;
const MAX_SINGLE_ACTION_SCREENSHOT_CHARS = 4 * 1024 * 1024;
const MAX_TOTAL_ACTION_SCREENSHOTS_CHARS = 8 * 1024 * 1024;

export function capActionScreenshots(raw: unknown): string[] {
  if (!Array.isArray(raw) || raw.length === 0) return [];
  const out: string[] = [];
  let totalChars = 0;
  for (const entry of raw) {
    if (out.length >= MAX_ACTION_SCREENSHOTS) break;
    if (typeof entry !== 'string' || entry.length === 0 || entry.length > MAX_SINGLE_ACTION_SCREENSHOT_CHARS) {
      continue;
    }
    if (totalChars + entry.length > MAX_TOTAL_ACTION_SCREENSHOTS_CHARS) {
      continue;
    }
    out.push(entry);
    totalChars += entry.length;
  }
  return out;
}
