/** Stores and bounds the screenshots a browser node returns. */

import { base64ToBytes } from './bytes';
import { MAX_ARTIFACT_CONTENT_BYTES, writeArtifactToR2 } from './storage';

interface Owner {
  bucket: R2Bucket;
  userId: string;
  isPrivate: boolean;
}

interface StoredShot {
  artifactId: string;
  mimeType: 'image/png' | 'image/jpeg';
  bytes: number;
}

async function storeShot(base64: string, { bucket, userId, isPrivate }: Owner): Promise<StoredShot | undefined> {
  const text = base64.trim();
  if (!text || text.length > Math.ceil((MAX_ARTIFACT_CONTENT_BYTES * 4) / 3) + 16) return undefined;
  try {
    const rawBytes = base64ToBytes(text);
    if (rawBytes.length === 0 || rawBytes.length > MAX_ARTIFACT_CONTENT_BYTES) return undefined;
    const { blobSha256 } = await writeArtifactToR2({ bucket, rawBytes, retention: 'transient', userId, privateOnly: isPrivate });
    const isJpeg = rawBytes[0] === 0xff && rawBytes[1] === 0xd8 && rawBytes[2] === 0xff;
    return { artifactId: blobSha256, mimeType: isJpeg ? 'image/jpeg' : 'image/png', bytes: rawBytes.byteLength };
  } catch {
    return undefined;
  }
}

/** Stores the screenshots in a node's answer, which has no storage of its own, and adds their references to the answer. */
export async function storeNodeScreenshots(body: Record<string, unknown>, owner: Owner): Promise<void> {
  if (typeof body.screenshotBase64 === 'string') {
    const shot = await storeShot(body.screenshotBase64, owner);
    if (shot) Object.assign(body, { screenshotArtifactId: shot.artifactId, screenshotMimeType: shot.mimeType, screenshotBytes: shot.bytes });
  }
  if (!Array.isArray(body.actionScreenshots)) return;
  // References replace the pictures, in the same order. Without all of them, the caller keeps the pictures.
  const refs: StoredShot[] = [];
  for (const shot of body.actionScreenshots.filter((s): s is string => typeof s === 'string')) {
    const ref = await storeShot(shot, { ...owner, isPrivate: true });
    if (!ref) return;
    refs.push(ref);
  }
  if (refs.length > 0) body.actionScreenshotArtifacts = refs;
}
