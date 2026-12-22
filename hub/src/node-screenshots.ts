/** Stores and bounds the screenshots a browser node returns. */

import { base64ToBytes } from './bytes';
import { writeArtifactToR2 } from './storage';
import { callCoreWasm } from './wasm-bridge';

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
  const pre = callCoreWasm<{ ok: boolean }>('node_screenshots_check', { action: 'check', base64Len: text.length, decodedLen: -1 });
  if (!pre.ok) return undefined;
  try {
    const rawBytes = base64ToBytes(text);
    const checked = callCoreWasm<{ ok: boolean; mimeType?: 'image/png' | 'image/jpeg' }>('node_screenshots_check', {
      action: 'check',
      base64Len: text.length,
      decodedLen: rawBytes.byteLength,
      magic: [rawBytes[0] ?? 0, rawBytes[1] ?? 0, rawBytes[2] ?? 0],
    });
    if (!checked.ok || !checked.mimeType) return undefined;
    const { blobSha256 } = await writeArtifactToR2({ bucket, rawBytes, retention: 'transient', userId, privateOnly: isPrivate });
    return { artifactId: blobSha256, mimeType: checked.mimeType, bytes: rawBytes.byteLength };
  } catch {
    return undefined;
  }
}

/** Stores the screenshots in a node's answer, which has no storage of its own, and adds their references to the answer. */
export async function storeNodeScreenshots(body: Record<string, unknown>, owner: Owner): Promise<void> {
  let mainShot: StoredShot | undefined;
  if (typeof body.screenshotBase64 === 'string') {
    mainShot = await storeShot(body.screenshotBase64, owner);
  }
  const actionStrings = Array.isArray(body.actionScreenshots)
    ? body.actionScreenshots.filter((s): s is string => typeof s === 'string')
    : [];
  const refs: StoredShot[] = [];
  for (const shot of actionStrings) {
    const ref = await storeShot(shot, { ...owner, isPrivate: true });
    if (!ref) break;
    refs.push(ref);
  }
  if (!mainShot && refs.length === 0) return;
  const { fields } = callCoreWasm<{ fields: Record<string, unknown> }>('node_screenshots_check', {
    action: 'attach',
    mainShot: mainShot ?? null,
    expectedActionCount: actionStrings.length,
    actionShots: refs,
  });
  Object.assign(body, fields);
}
