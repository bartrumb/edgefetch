/**
 * Wikipedia / Wikimedia Access & Cleanup Bridge (`hub/src/wikipedia.ts`) — delegates URL parsing, namespace guards,
 * robots suggestions, and linear MediaWiki Markdown cleanup to Go `internal/extract/wikipedia.go` via `edgefetch-core.wasm`,
 * while keeping per-isolate caller quota & sitemap LRU caches at the Cloudflare Worker edge.
 */

import { callCoreWasm } from './wasm-bridge';
export const DEFAULT_WIKIPEDIA_HOURLY_ARTICLE_LIMIT = 200;

const WIKIPEDIA_QUOTA_WINDOW_MS = 60 * 60_000;
const MAX_WIKIPEDIA_QUOTA_BUCKETS = 4_096;

export const WIKIPEDIA_BULK_CHANNELS = Object.freeze({
  wikimediaEnterprise: 'https://enterprise.wikimedia.com/',
  dumps: 'https://dumps.wikimedia.org/',
  huggingFaceDataset: 'https://huggingface.co/datasets/wikimedia/wikipedia',
});

export interface ParsedWikipediaArticle {
  canonicalUrl: string;
  host: string;
  lang: string;
  title: string;
  encodedTitle: string;
  sectionAnchor?: string;
  canonicalTitle?: string;
  underscoredTitle?: string;
}

export function parseWikipediaArticleUrl(rawUrl: string): ParsedWikipediaArticle | null {
  return callCoreWasm<{ article: ParsedWikipediaArticle | null }>('wiki_parse_url', {
    url: String(rawUrl ?? ''),
  }).article;
}

interface WikipediaQuotaBucketEntry {
  stamps: number[];
  blocked: boolean;
}

const wikipediaCallerBuckets = new Map<string, WikipediaQuotaBucketEntry>();
let customHourlyLimitForTests: number | null = null;

export function resetWikipediaStateForTests(customHourlyLimit?: number | null): void {
  wikipediaCallerBuckets.clear();
  customHourlyLimitForTests = typeof customHourlyLimit === 'number' && customHourlyLimit > 0 ? customHourlyLimit : null;
}

export interface WikipediaBulkChannelBlock {
  ok: false;
  outcome: 'use_bulk_channel';
  error: 'use_bulk_channel';
  retryable: false;
  host: string;
  limitPerHour: number;
  requestsInWindow: number;
  message: string;
  bulkChannels: typeof WIKIPEDIA_BULK_CHANNELS;
}

function makeBulkChannelBlock(host: string, limit: number, requestsInWindow: number): WikipediaBulkChannelBlock {
  return {
    ok: false,
    outcome: 'use_bulk_channel',
    error: 'use_bulk_channel',
    retryable: false,
    host,
    limitPerHour: limit,
    requestsInWindow,
    message:
      `Exceeded polite single-article limit (${limit} requests/hour on ${host}). ` +
      `For bulk or structured corpus work, use Wikimedia Enterprise (${WIKIPEDIA_BULK_CHANNELS.wikimediaEnterprise}), ` +
      `Wikimedia Dumps (${WIKIPEDIA_BULK_CHANNELS.dumps}), or the Hugging Face wikimedia/wikipedia dataset (${WIKIPEDIA_BULK_CHANNELS.huggingFaceDataset}).`,
    bulkChannels: WIKIPEDIA_BULK_CHANNELS,
  };
}

function sweepExpiredWikipediaBuckets(cutoff: number): void {
  for (const [k, entry] of wikipediaCallerBuckets.entries()) {
    let firstValid = 0;
    while (firstValid < entry.stamps.length && entry.stamps[firstValid]! <= cutoff) {
      firstValid++;
    }
    if (firstValid >= entry.stamps.length) {
      wikipediaCallerBuckets.delete(k);
    } else if (firstValid > 0) {
      entry.stamps = entry.stamps.slice(firstValid);
    }
  }
}

export function checkAndRecordWikipediaArticleQuota(params: {
  callerKey: string;
  host: string;
  now?: number;
  limitPerHour?: number;
}): { allowed: true; count: number; limitPerHour: number } | { allowed: false; block: WikipediaBulkChannelBlock } {
  const now = params.now ?? Date.now();
  const limit = params.limitPerHour ?? customHourlyLimitForTests ?? DEFAULT_WIKIPEDIA_HOURLY_ARTICLE_LIMIT;
  const host = params.host.trim().toLowerCase().replace(/\.+$/, '');
  const caller = (params.callerKey || 'owner').trim().slice(0, 96) || 'owner';
  const bucketKey = `${caller}|${host}`;
  const cutoff = now - WIKIPEDIA_QUOTA_WINDOW_MS;

  const existing = wikipediaCallerBuckets.get(bucketKey);
  let stamps: number[];
  if (existing) {
    let firstValid = 0;
    while (firstValid < existing.stamps.length && existing.stamps[firstValid]! <= cutoff) {
      firstValid++;
    }
    stamps = firstValid > 0 ? existing.stamps.slice(firstValid) : existing.stamps;
    wikipediaCallerBuckets.delete(bucketKey);
  } else {
    stamps = [];
  }

  if (stamps.length >= limit) {
    if (wikipediaCallerBuckets.size < MAX_WIKIPEDIA_QUOTA_BUCKETS) {
      wikipediaCallerBuckets.set(bucketKey, { stamps, blocked: true });
    } else {
      sweepExpiredWikipediaBuckets(cutoff);
      if (wikipediaCallerBuckets.size < MAX_WIKIPEDIA_QUOTA_BUCKETS) {
        wikipediaCallerBuckets.set(bucketKey, { stamps, blocked: true });
      }
    }
    return { allowed: false, block: makeBulkChannelBlock(host, limit, stamps.length) };
  }

  if (wikipediaCallerBuckets.size >= MAX_WIKIPEDIA_QUOTA_BUCKETS) {
    sweepExpiredWikipediaBuckets(cutoff);
    if (wikipediaCallerBuckets.size >= MAX_WIKIPEDIA_QUOTA_BUCKETS) {
      return { allowed: false, block: makeBulkChannelBlock(host, limit, limit) };
    }
  }

  stamps.push(now);
  wikipediaCallerBuckets.set(bucketKey, { stamps, blocked: stamps.length >= limit });
  return { allowed: true, count: stamps.length, limitPerHour: limit };
}
