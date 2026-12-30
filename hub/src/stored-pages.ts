/**
 * Pages that were saved earlier, as Markdown: what a raw fetch stored, and what the browser extension clipped. Go does the
 * conversion (internal/docformat). Markdown made from a stored artifact is kept in `ARTIFACTS` under its content hash.
 */
import { readCapped, sha256Hex } from './bytes';
import { isContentVerifiedInMetaD1 } from './ingest';
import { MAX_ARTIFACT_CONTENT_BYTES, readVerifiedArtifactFromR2, SCRAPE_PIPELINE_VERSION } from './storage';
import { callCoreWasm, callCoreWasmRaw, MAX_WASM_INPUT_BYTES, WasmInputBudgetExceededError } from './wasm-bridge';

export interface StoredPage {
  title?: string;
  description?: string;
  language?: string;
  markdown: string;
  /** `active`, or why the page should not be indexed, such as `soft_404` or `login_wall`. */
  state: string;
}

const utf8Encoder = new TextEncoder();

/** Converts a saved page. Returns null when it holds no text or exceeds the WASM input budget. */
export function renderStoredPage(
  body: string | Uint8Array,
  page: { contentType: string; url: string; title?: string; wholePage?: boolean },
): StoredPage | null {
  if (body.length > MAX_WASM_INPUT_BYTES) return null;
  const bodyBytes = typeof body === 'string' ? utf8Encoder.encode(body) : body;
  if (bodyBytes.byteLength > MAX_WASM_INPUT_BYTES) return null;
  const boundedPage = {
    contentType: page.contentType.slice(0, 256),
    url: page.url.slice(0, 8192),
    ...(page.title !== undefined ? { title: page.title.slice(0, 1024) } : {}),
    ...(page.wholePage !== undefined ? { wholePage: page.wholePage } : {}),
  };
  try {
    return callCoreWasmRaw<{ page: StoredPage | null }>('render_stored_page', boundedPage, bodyBytes).page;
  } catch (err) {
    if (err instanceof WasmInputBudgetExceededError) return null;
    throw err;
  }
}

export type DeriveDocumentResult =
  | {
      status: 'derived' | 'cached';
      documentId: string;
      contentSha256: string;
      pipelineVersion: number;
      r2Key: string;
      bytes: number;
      title?: string;
      language?: string;
      markdown?: string;
      state?: string;
    }
  | { status: 'unverified' | 'expired' | 'unsupported'; contentSha256: string };

/**
 * Makes the Markdown of a stored artifact, or finds it when it was made before. A node's claim about what it stored is
 * never trusted: the hub must have checked the content hash first.
 */
export async function deriveMarkdownDocument(params: {
  bucket: R2Bucket;
  metaDb: D1Database;
  blobSha256: string;
  contentSha256: string;
  contentType?: string;
  baseUrl?: string;
  now?: number;
  alreadyVerified?: boolean;
  preloadedBytes?: Uint8Array;
  includeMarkdown?: boolean;
}): Promise<DeriveDocumentResult> {
  const { bucket, metaDb, blobSha256, contentSha256, contentType = 'text/html', baseUrl = '', now = Date.now() } = params;
  const pipelineVersion = SCRAPE_PIPELINE_VERSION;
  if (typeof blobSha256 !== 'string' || blobSha256.length !== 64 || typeof contentSha256 !== 'string' || contentSha256.length !== 64) {
    return { status: 'unverified', contentSha256: typeof contentSha256 === 'string' ? contentSha256 : '' };
  }
  const derivedPlan = callCoreWasm<{ valid: boolean; r2Key?: string; docHashInput?: string }>('storage_derived_plan', {
    blobSha256,
    contentSha256,
    format: 'markdown',
    version: pipelineVersion,
  });
  if (!derivedPlan.valid) return { status: 'unverified', contentSha256 };
  if (!params.alreadyVerified && !(await isContentVerifiedInMetaD1(metaDb, contentSha256))) {
    return { status: 'unverified', contentSha256 };
  }
  const known = await metaDb
    .prepare(
      `SELECT id, r2_key, bytes, title, language FROM documents
       WHERE content_sha256 = ? AND format = 'markdown' AND pipeline_version = ? LIMIT 1`,
    )
    .bind(contentSha256, pipelineVersion)
    .first<{ id: string; r2_key: string; bytes: number; title: string | null; language: string | null }>();
  const kept = known && (params.includeMarkdown ? await bucket.get(known.r2_key) : await bucket.head(known.r2_key));
  if (known && kept) {
    let cachedMarkdown: string | undefined;
    if (params.includeMarkdown) {
      const bodyObj = kept as R2ObjectBody;
      if (bodyObj.body) {
        try {
          cachedMarkdown = new TextDecoder().decode(await readCapped(bodyObj.body, MAX_ARTIFACT_CONTENT_BYTES));
        } catch {
          return { status: 'unsupported', contentSha256 };
        }
      } else {
        const txt = await bodyObj.text();
        if (txt.length > MAX_ARTIFACT_CONTENT_BYTES) return { status: 'unsupported', contentSha256 };
        cachedMarkdown = txt;
      }
    }
    return {
      status: 'cached',
      documentId: known.id,
      contentSha256,
      pipelineVersion,
      r2Key: known.r2_key,
      bytes: known.bytes,
      ...(known.title ? { title: known.title } : {}),
      ...(known.language ? { language: known.language } : {}),
      ...(kept.customMetadata?.state ? { state: kept.customMetadata.state } : {}),
      ...(cachedMarkdown !== undefined ? { markdown: cachedMarkdown } : {}),
    };
  }

  let bytes = params.preloadedBytes;
  if (!bytes) {
    const loaded = await readVerifiedArtifactFromR2({ bucket, blobSha256, preferredRetention: 'stored', expectedContentSha256: contentSha256 });
    if (!loaded.ok) return { status: 'expired', contentSha256 };
    bytes = loaded.bytes;
  }
  const page = renderStoredPage(bytes, { contentType, url: baseUrl });
  if (!page) return { status: 'unsupported', contentSha256 };

  const { title, language, markdown, state } = page;
  const { r2Key, documentId } = callCoreWasm<{ r2Key: string; documentId: string }>('storage_derived_plan', {
    blobSha256,
    contentSha256,
    format: 'markdown',
    version: pipelineVersion,
    docKeySha256: await sha256Hex(derivedPlan.docHashInput!),
  });
  const out = new TextEncoder().encode(markdown);
  await bucket.put(r2Key, out, {
    httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
    customMetadata: { contentSha256, pipelineVersion: String(pipelineVersion), state },
  });
  await metaDb
    .prepare(
      `INSERT INTO documents (id, content_sha256, format, pipeline_version, r2_key, title, language, bytes, created_at)
       VALUES (?, ?, 'markdown', ?, ?, ?, ?, ?, ?)
       ON CONFLICT(content_sha256, format, pipeline_version) DO UPDATE SET
         r2_key = excluded.r2_key,
         title = COALESCE(excluded.title, documents.title),
         language = COALESCE(excluded.language, documents.language),
         bytes = excluded.bytes`,
    )
    .bind(documentId, contentSha256, pipelineVersion, r2Key, title ?? null, language ?? null, out.byteLength, now)
    .run();
  return {
    status: 'derived',
    documentId,
    contentSha256,
    pipelineVersion,
    r2Key,
    bytes: out.byteLength,
    state,
    ...(title ? { title } : {}),
    ...(language ? { language } : {}),
    ...(params.includeMarkdown ? { markdown } : {}),
  };
}
