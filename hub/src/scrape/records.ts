/** Structured records: URL sanitizing, PII redaction, product backfill and inline size budgets. */

import { percentEncodeUnsafeRecordUrlChars, sanitizeSchemaHttpsUrl } from '../extractors/schema-org';
import { callCoreWasm, isWasmInputBudgetExceededError } from '../wasm-bridge';
import { redactPiiText, sanitizeScrapedMetadataField } from './text';
import type { ScrapeRequestPayload } from './types';

export function sanitizeRecordUrlsDeep<T>(
  value: T,
  depth = 0,
  memo?: WeakMap<object, unknown>,
  inStack?: WeakSet<object>,
): T {
  if (depth > 16 || value === null || value === undefined) return value;
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (/^https?:\/\/\S+$/i.test(trimmed)) {
      const encoded = percentEncodeUnsafeRecordUrlChars(trimmed);
      return (encoded === value ? value : encoded) as unknown as T;
    }
    return value;
  }
  if (typeof value !== 'object') return value;
  const obj = value as object;
  const cache = memo ?? new WeakMap<object, unknown>();
  const stack = inStack ?? new WeakSet<object>();
  if (stack.has(obj)) return (Array.isArray(value) ? [] : {}) as unknown as T;
  if (cache.has(obj)) return cache.get(obj) as T;
  stack.add(obj);
  try {
    if (Array.isArray(value)) {
      let changed = false;
      const out = new Array<unknown>(value.length);
      for (let i = 0; i < value.length; i++) {
        const orig = value[i];
        const next = sanitizeRecordUrlsDeep(orig, depth + 1, cache, stack);
        if (next !== orig) changed = true;
        out[i] = next;
      }
      const res = (changed ? out : value) as unknown as T;
      cache.set(obj, res);
      return res;
    }
    const src = value as Record<string, unknown>;
    let cloned: Record<string, unknown> | null = null;
    const keys = Object.keys(src);
    for (let i = 0; i < keys.length; i++) {
      const k = keys[i]!;
      const orig = src[k];
      const next = sanitizeRecordUrlsDeep(orig, depth + 1, cache, stack);
      if (next !== orig) {
        if (!cloned) cloned = { ...src };
        cloned[k] = next;
      }
    }
    const res = (cloned ?? value) as unknown as T;
    cache.set(obj, res);
    return res;
  } finally {
    stack.delete(obj);
  }
}

function nonEmptyTrimmedStr(val: unknown): string | undefined {
  if (typeof val !== 'string') return undefined;
  const trimmed = val.trim();
  return trimmed ? trimmed : undefined;
}

function normalizeProductPriceFromRecord(val: unknown): number | string | undefined {
  if (typeof val === 'number' && Number.isFinite(val) && val > 0) return val;
  if (typeof val === 'string') {
    const trimmed = val.trim();
    if (!trimmed) return undefined;
    if (/^\d+(?:\.\d+)?$/.test(trimmed)) {
      const parsed = Number(trimmed);
      if (Number.isFinite(parsed) && parsed > 0) return parsed;
    }
    return trimmed;
  }
  return undefined;
}

function normalizeProductAvailabilityFromRecord(val: unknown): string | undefined {
  if (typeof val === 'boolean') return val ? 'InStock' : 'OutOfStock';
  if (typeof val !== 'string') return undefined;
  const stripped = val.trim().replace(/^https?:\/\/schema\.org\//i, '');
  if (!stripped) return undefined;
  const low = stripped.toLowerCase().replace(/\s+/g, ' ');
  if (
    low.includes('not in stock') ||
    low.includes('not-in-stock') ||
    low.includes('not instock') ||
    low.includes('not available') ||
    low.includes('no longer available') ||
    low.includes('out of stock') ||
    low.includes('outofstock') ||
    low.includes('sold out') ||
    low.includes('unavailable')
  ) {
    return 'OutOfStock';
  }
  if (low.includes('preorder') || low.includes('pre-order')) return 'PreOrder';
  if (low.includes('backorder') || low.includes('back-order')) return 'BackOrder';
  if (low.includes('in stock') || low.includes('instock') || low === 'available') return 'InStock';
  return stripped;
}

function isProductBearingRecord(record: Record<string, unknown>): boolean {
  if (typeof record.platform === 'string' && record.platform.trim()) return true;
  if (Array.isArray(record.variants) && record.variants.length > 0) return true;
  for (const k of ['sku', 'gtin', 'gtin13', 'mpn', 'price', 'availability', 'available', 'priceCurrency', 'currency', 'vendor', 'brand']) {
    const v = record[k];
    if (v !== undefined && v !== null && v !== '') return true;
  }
  return false;
}

export function backfillProductFromRecord(
  productOut: Record<string, unknown> | null,
  record: Record<string, unknown> | undefined,
  ctx: {
    finalUrl: string;
    fallbackTitle?: string;
    fallbackDescription?: string;
    preferRecordAvailability?: boolean;
  },
): Record<string, unknown> | null {
  if (!record || typeof record !== 'object' || Array.isArray(record)) return productOut;
  if (!productOut && !isProductBearingRecord(record)) return null;

  const variantsRaw = Array.isArray(record.variants)
    ? record.variants.filter((v): v is Record<string, unknown> => Boolean(v && typeof v === 'object' && !Array.isArray(v)))
    : [];
  const v0 = variantsRaw[0];
  const out: Record<string, unknown> = productOut ? { ...productOut } : {};

  if (!nonEmptyTrimmedStr(out.url)) {
    out.url = sanitizeSchemaHttpsUrl(record.url, ctx.finalUrl) ?? ctx.finalUrl;
  }
  if (!nonEmptyTrimmedStr(out.title)) {
    const t = nonEmptyTrimmedStr(record.title) ?? nonEmptyTrimmedStr(record.name) ?? nonEmptyTrimmedStr(ctx.fallbackTitle);
    if (t) out.title = t;
  }
  if (!nonEmptyTrimmedStr(out.description)) {
    const d =
      nonEmptyTrimmedStr(record.descriptionText) ??
      nonEmptyTrimmedStr(record.description) ??
      nonEmptyTrimmedStr(ctx.fallbackDescription);
    if (d) out.description = d;
  }
  if (!nonEmptyTrimmedStr(out.brand)) {
    const b = nonEmptyTrimmedStr(record.brand) ?? nonEmptyTrimmedStr(record.vendor) ?? nonEmptyTrimmedStr(record.manufacturer);
    if (b) out.brand = b;
  }
  if (!nonEmptyTrimmedStr(out.sku)) {
    const s = nonEmptyTrimmedStr(record.sku) ?? nonEmptyTrimmedStr(v0?.sku);
    if (s) out.sku = s;
  }
  if (!nonEmptyTrimmedStr(out.mpn)) {
    const m = nonEmptyTrimmedStr(record.mpn);
    if (m) out.mpn = m;
  }
  if (!nonEmptyTrimmedStr(out.gtin)) {
    const g =
      nonEmptyTrimmedStr(record.gtin) ??
      nonEmptyTrimmedStr(record.gtin13) ??
      nonEmptyTrimmedStr(record.upc) ??
      nonEmptyTrimmedStr(record.ean) ??
      nonEmptyTrimmedStr(v0?.barcode);
    if (g) out.gtin = g;
  }
  if (out.price === undefined || out.price === null || out.price === '') {
    const p = normalizeProductPriceFromRecord(record.price ?? v0?.price);
    if (p !== undefined) out.price = p;
  }
  if (!nonEmptyTrimmedStr(out.currency)) {
    const c =
      nonEmptyTrimmedStr(record.currency) ??
      nonEmptyTrimmedStr(record.priceCurrency) ??
      nonEmptyTrimmedStr(v0?.currency);
    if (c) out.currency = c;
  }
  const topAvail = normalizeProductAvailabilityFromRecord(record.availability ?? record.available);
  let variantAggAvail: string | undefined;
  if (!topAvail && variantsRaw.length > 0) {
    const normAvails: string[] = [];
    for (const vr of variantsRaw) {
      const va = normalizeProductAvailabilityFromRecord(vr.availability ?? vr.available);
      if (va) normAvails.push(va);
    }
    if (normAvails.length === 1) {
      variantAggAvail = normAvails[0];
    } else if (normAvails.length > 1) {
      variantAggAvail =
        normAvails.find((a) => a === 'InStock') ??
        normAvails.find((a) => a === 'PreOrder') ??
        normAvails.find((a) => a === 'BackOrder') ??
        normAvails[0];
    }
  }
  const recordAvail = topAvail ?? variantAggAvail;
  const existingAvail = normalizeProductAvailabilityFromRecord(out.availability);
  if (ctx.preferRecordAvailability && recordAvail) {
    out.availability = recordAvail;
  } else if (existingAvail) {
    out.availability = existingAvail;
  } else if (recordAvail) {
    out.availability = recordAvail;
  }
  if (!Array.isArray(out.images) || out.images.length === 0) {
    const imgSet = new Set<string>();
    const rawCandidates: unknown[] = [];
    if (Array.isArray(record.images)) rawCandidates.push(...record.images);
    if (record.image !== undefined) rawCandidates.push(record.image);
    if (v0?.image !== undefined) rawCandidates.push(v0.image);
    for (const cand of rawCandidates) {
      const urlCand =
        typeof cand === 'string'
          ? cand
          : cand && typeof cand === 'object' && !Array.isArray(cand)
            ? (cand as Record<string, unknown>).url ?? (cand as Record<string, unknown>).src
            : undefined;
      const safe = sanitizeSchemaHttpsUrl(urlCand, ctx.finalUrl);
      if (safe) imgSet.add(safe);
      if (imgSet.size >= 20) break;
    }
    if (imgSet.size > 0) out.images = [...imgSet];
  }
  if ((!Array.isArray(out.variants) || out.variants.length === 0) && variantsRaw.length > 0) {
    const mappedVariants = variantsRaw.slice(0, 30).map((vr) => {
      const vm: Record<string, unknown> = {};
      const vn = nonEmptyTrimmedStr(vr.title) ?? nonEmptyTrimmedStr(vr.name);
      if (vn) vm.name = vn;
      const vs = nonEmptyTrimmedStr(vr.sku);
      if (vs) vm.sku = vs;
      const vp = normalizeProductPriceFromRecord(vr.price);
      if (vp !== undefined) vm.price = vp;
      const vc = nonEmptyTrimmedStr(vr.currency) ?? nonEmptyTrimmedStr(vr.priceCurrency);
      if (vc) vm.currency = vc;
      const va = normalizeProductAvailabilityFromRecord(vr.availability ?? vr.available);
      if (va) vm.availability = va;
      return vm;
    });
    if (mappedVariants.length > 0) out.variants = mappedVariants;
  }

  return Object.keys(out).length > 0 ? out : null;
}

const MAX_NODE_SUPPLIED_LINKS = 1_000;

/**
 * Returns `item` with node-supplied `links` / `favicon` passed through `sanitizeSchemaHttpsUrl` (https-only, public
 * host, unsafe-char percent-encoding): unsafe / private / non-https entries are dropped, duplicates collapsed.
 */
export function sanitizeNodeSuppliedUrls<T extends Record<string, unknown>>(item: T, baseUrl: string): T {
  const out: Record<string, unknown> = { ...item };
  if ('links' in item) {
    const links: string[] = [];
    if (Array.isArray(item.links)) {
      const seen = new Set<string>();
      for (const raw of item.links) {
        if (links.length >= MAX_NODE_SUPPLIED_LINKS) break;
        if (typeof raw !== 'string' || !raw || raw.length > 8_192) continue;
        const safe = sanitizeSchemaHttpsUrl(raw, baseUrl);
        if (safe && !seen.has(safe)) {
          seen.add(safe);
          links.push(safe);
        }
      }
    }
    out.links = links;
  }
  if ('favicon' in item) {
    const safeFavicon =
      typeof item.favicon === 'string' && item.favicon && item.favicon.length <= 8_192
        ? sanitizeSchemaHttpsUrl(item.favicon, baseUrl)
        : undefined;
    if (safeFavicon) out.favicon = safeFavicon;
    else delete out.favicon;
  }
  if ('images' in item) {
    // Node-supplied images get the same URL treatment as links; alt text is kept as plain bounded text.
    const images: Array<{ url: string; alt?: string }> = [];
    if (Array.isArray(item.images)) {
      const seen = new Set<string>();
      for (const raw of item.images as unknown[]) {
        if (images.length >= MAX_NODE_SUPPLIED_LINKS) break;
        const rawUrl = typeof raw === 'string' ? raw : raw && typeof raw === 'object' ? (raw as { url?: unknown }).url : undefined;
        if (typeof rawUrl !== 'string' || !rawUrl || rawUrl.length > 8_192) continue;
        const safe = sanitizeSchemaHttpsUrl(rawUrl, baseUrl);
        if (!safe || seen.has(safe)) continue;
        seen.add(safe);
        const rawAlt = raw && typeof raw === 'object' ? (raw as { alt?: unknown }).alt : undefined;
        const alt = typeof rawAlt === 'string' ? sanitizeScrapedMetadataField(rawAlt, 300) : undefined;
        images.push(alt ? { url: safe, alt } : { url: safe });
      }
    }
    out.images = images;
  }
  return out as T;
}

export function redactPiiDeep<T>(
  value: T,
  depth = 0,
  memo?: WeakMap<object, unknown>,
  inStack?: WeakSet<object>,
): T {
  if (depth > 16 || value === null || value === undefined) return value;
  if (typeof value === 'string') {
    let redacted = redactPiiText(value);
    if (redacted !== value && /^https?:\/\/\S+$/i.test(value.trim())) {
      redacted = percentEncodeUnsafeRecordUrlChars(redacted);
    }
    return redacted as unknown as T;
  }
  if (typeof value !== 'object') return value;
  const obj = value as object;
  const cache = memo ?? new WeakMap<object, unknown>();
  const stack = inStack ?? new WeakSet<object>();
  if (stack.has(obj)) return (Array.isArray(value) ? [] : {}) as unknown as T;
  if (cache.has(obj)) return cache.get(obj) as T;
  stack.add(obj);
  try {
    if (Array.isArray(value)) {
      let changed = false;
      const out = new Array<unknown>(value.length);
      for (let i = 0; i < value.length; i++) {
        const orig = value[i];
        const next = redactPiiDeep(orig, depth + 1, cache, stack);
        if (next !== orig) changed = true;
        out[i] = next;
      }
      const res = (changed ? out : value) as unknown as T;
      cache.set(obj, res);
      return res;
    }
    const src = value as Record<string, unknown>;
    let cloned: Record<string, unknown> | null = null;
    const keys = Object.keys(src);
    for (let i = 0; i < keys.length; i++) {
      const k = keys[i]!;
      const orig = src[k];
      const next = redactPiiDeep(orig, depth + 1, cache, stack);
      if (next !== orig) {
        if (!cloned) cloned = { ...src };
        cloned[k] = next;
      }
    }
    const res = (cloned ?? value) as unknown as T;
    cache.set(obj, res);
    return res;
  } finally {
    stack.delete(obj);
  }
}

export function applyRecordsMaxCharsBudget<T>(
  records: T[] | undefined,
  maxChars: number | undefined,
  markdownLen: number,
  existingTotal?: number,
  existingReturned?: number,
  existingTruncated?: boolean,
  recordsRequested = true,
): {
  records: T[] | undefined;
  total?: number;
  returned?: number;
  truncated?: boolean;
} {
  if (records === undefined) {
    return {
      records: undefined,
      ...(existingTotal !== undefined ? { total: existingTotal } : {}),
      ...(existingReturned !== undefined ? { returned: existingReturned } : {}),
      ...(existingTruncated !== undefined ? { truncated: existingTruncated } : {}),
    };
  }
  if (maxChars === undefined) {
    return {
      records,
      ...(existingTotal !== undefined ? { total: existingTotal } : {}),
      ...(existingReturned !== undefined ? { returned: existingReturned } : {}),
      ...(existingTruncated !== undefined ? { truncated: existingTruncated } : {}),
    };
  }
  // Budgeting lives in Go (extract.BudgetRecordsForMaxChars): records are kept whole while they fit; if even the
  // first does not fit, it is kept with long string values trimmed, unless maxChars is too small for any record.
  let budgeted: { records: T[] | null; truncated: boolean };
  try {
    budgeted = callCoreWasm<{ records: T[] | null; truncated: boolean }>('budget_records', {
      records,
      maxChars,
      markdownLen,
    });
  } catch (err) {
    // Records over the 4 MiB WASM input cap cannot fit any maxChars budget; report them as fully truncated.
    if (!isWasmInputBudgetExceededError(err)) throw err;
    budgeted = { records: [], truncated: true };
  }
  if (!budgeted.truncated) {
    return {
      records,
      ...(existingTotal !== undefined ? { total: existingTotal } : {}),
      ...(existingReturned !== undefined ? { returned: existingReturned } : {}),
      ...(existingTruncated !== undefined ? { truncated: existingTruncated } : {}),
    };
  }
  // `records: null` means not even `[]` fits the budget, so the field is omitted.
  return {
    records: budgeted.records ?? undefined,
    total: existingTotal ?? records.length,
    returned: budgeted.records?.length ?? 0,
    truncated: true,
  };
}

/** The scrape's inline character budget: explicit `maxChars`, else the caller's `defaultMaxChars` (MCP), else none. */
export function resolveScrapeMaxChars(payload: Pick<ScrapeRequestPayload, 'maxChars' | 'defaultMaxChars'>): number | undefined {
  return typeof payload.maxChars === 'number' && Number.isFinite(payload.maxChars)
    ? Math.min(500_000, Math.max(500, Math.floor(payload.maxChars)))
    : typeof payload.defaultMaxChars === 'number' && Number.isFinite(payload.defaultMaxChars)
      ? Math.min(500_000, Math.max(500, Math.floor(payload.defaultMaxChars)))
      : undefined;
}

/**
 * Keeps inline `records[]` (catalog / twin / adapter rows) within the same character budget as `markdown`. A Shopify
 * collection asked for `maxChars: 600` returned 50 full products (~439 KB) inline, more than an MCP client accepts in
 * one tool result. Whole records are kept from the front while they fit; the body then says how many were dropped and
 * where to get the rest. Callers without a budget (REST without `maxChars`) keep the full array.
 */
export function capInlineRecordsToBudget(body: Record<string, unknown>, budgetChars: number): Record<string, unknown> {
  return capInlineArrayToBudget(capInlineArrayToBudget(body, 'records', budgetChars), 'jobs', budgetChars);
}

/** `capInlineRecordsToBudget` for one array field (`records` or ATS board `jobs`), adding `<key>Truncated` etc. */
function capInlineArrayToBudget(body: Record<string, unknown>, key: 'records' | 'jobs', budgetChars: number): Record<string, unknown> {
  const records = body[key];
  if (!Array.isArray(records) || records.length === 0) return body;
  // Same Go policy as the scrape records budget (`budget_records`): whole records in order, and a first record that
  // does not fit is trimmed rather than dropped, so a single large record no longer collapses to [] with total 1.
  let budgeted: { records: unknown[] | null; truncated: boolean };
  try {
    budgeted = callCoreWasm<{ records: unknown[] | null; truncated: boolean }>('budget_records', {
      records,
      maxChars: budgetChars,
      markdownLen: 0,
    });
  } catch (err) {
    if (!isWasmInputBudgetExceededError(err)) throw err;
    budgeted = { records: [], truncated: true };
  }
  if (!budgeted.truncated) return body;
  const kept = budgeted.records ?? [];
  return {
    ...body,
    [key]: kept,
    [`${key}Truncated`]: true,
    [`${key}Returned`]: kept.length,
    [`${key}Total`]: records.length,
    [`${key}Hint`]:
      `${key}[] trimmed to ${kept.length} of ${records.length} to fit maxChars ${budgetChars}. ` +
      'Raise maxChars (up to 500000), follow pagination when present, or page the raw response with read_artifact(artifactId).',
  };
}

/**
 * Keeps the scrape `chunks[]` (query-ranked passages, JSON record chunks) within the same inline budget
 * as `markdown`, so a large record array cannot carry a second, uncapped copy of the page past the MCP inline cap.
 * The policy (whole chunks, in order) is Go `extract.CapInlineChunks` via the `mcp_cap_inline_chunks` WASM op; this
 * only passes each chunk's heading + text size and reports the drop with a read_artifact pointer.
 */
export function capInlineChunksToBudget(body: Record<string, unknown>, budgetChars: number): Record<string, unknown> {
  const chunks = body.chunks;
  if (!Array.isArray(chunks) || chunks.length === 0) return body;
  const lengths = chunks.map((c) => {
    if (!c || typeof c !== 'object') return JSON.stringify(c ?? null).length;
    const { heading, text } = c as { heading?: unknown; text?: unknown };
    return (typeof heading === 'string' ? heading.length : 0) + (typeof text === 'string' ? text.length : 0);
  });
  const { keep, truncated } = callCoreWasm<{ keep: number; truncated: boolean }>('mcp_cap_inline_chunks', {
    lengths,
    budget: budgetChars,
  });
  if (!truncated) return body;
  const pointer =
    typeof body.markdownArtifactId === 'string' && body.markdownArtifactId
      ? body.markdownArtifactId
      : typeof body.artifactId === 'string' && body.artifactId
        ? body.artifactId
        : undefined;
  return {
    ...body,
    chunks: chunks.slice(0, keep),
    chunksTruncated: true,
    chunksReturned: keep,
    chunksTotal: chunks.length,
    chunksHint:
      `chunks[] trimmed to ${keep} of ${chunks.length} to fit maxChars ${budgetChars}. ` +
      (pointer
        ? `Page the full content with read_artifact({ artifactId: "${pointer}" }), raise maxChars, or pass allowLarge:true on MCP.`
        : 'Raise maxChars, pass allowLarge:true on MCP, or narrow the query / jsonFilter.'),
  };
}
