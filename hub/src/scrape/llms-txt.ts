/** `/llms.txt` parsing, and the per-isolate memory of companion `.md` pages and of origins without one. */

import { callCoreWasm } from '../wasm-bridge';
import type { ParsedLlmsTxt } from './types';

const COMPANION_MD_TTL_MS = 30 * 60_000;
const MAX_COMPANION_MD_ENTRIES = 2_048;
const companionMdUrlCache = new Map<string, { mdUrl: string; expiresAt: number }>();

export function resetCompanionMdCacheForTests(): void {
  companionMdUrlCache.clear();
}

export function recordCompanionMdUrl(mdUrlStr: string, now = Date.now()): void {
  if (!mdUrlStr || !/\.md$/i.test(mdUrlStr)) return;
  let u: URL;
  try {
    u = new URL(mdUrlStr);
  } catch {
    return;
  }
  if (
    u.protocol !== 'https:' ||
    u.username ||
    u.password ||
    (u.port && u.port !== '443') ||
    u.search ||
    u.hash
  ) {
    return;
  }
  const cleanMd = u.toString();
  const keys: string[] = [];
  if (/\/index\.md$/i.test(u.pathname)) {
    const dirWithSlash = `${u.origin}${u.pathname.slice(0, -'index.md'.length)}`;
    keys.push(dirWithSlash);
    if (dirWithSlash.endsWith('/') && dirWithSlash.length > u.origin.length + 1) {
      keys.push(dirWithSlash.slice(0, -1));
    }
  } else {
    const withoutExt = `${u.origin}${u.pathname.slice(0, -3)}`;
    keys.push(withoutExt, `${withoutExt}/`);
  }
  const expiresAt = now + COMPANION_MD_TTL_MS;
  for (const key of keys) {
    if (companionMdUrlCache.size >= MAX_COMPANION_MD_ENTRIES && !companionMdUrlCache.has(key)) {
      const oldest = companionMdUrlCache.keys().next().value;
      if (oldest !== undefined) companionMdUrlCache.delete(oldest);
    }
    companionMdUrlCache.set(key, { mdUrl: cleanMd, expiresAt });
  }
}

export function lookupCompanionMdUrl(pageUrlStr: string, now = Date.now()): string | undefined {
  if (!pageUrlStr || /\.md(?:$|[?#])/i.test(pageUrlStr)) return undefined;
  let key = pageUrlStr;
  try {
    const u = new URL(pageUrlStr);
    u.hash = '';
    key = u.toString();
  } catch {
    return undefined;
  }
  const hit = companionMdUrlCache.get(key);
  if (!hit) return undefined;
  if (now >= hit.expiresAt) {
    companionMdUrlCache.delete(key);
    return undefined;
  }
  return hit.mdUrl;
}

export function isSameHttpsOriginAs(candidateUrl: string, expectedOriginLower: string): boolean {
  if (!expectedOriginLower) return false;
  try {
    const u = new URL(candidateUrl);
    return (
      u.protocol === 'https:' &&
      !u.username &&
      !u.password &&
      (!u.port || u.port === '443') &&
      u.origin.toLowerCase() === expectedOriginLower
    );
  } catch {
    return false;
  }
}

export function recordCompanionMdLinksFromLlmsPayload(
  llmsPayload: unknown,
  allowedOriginsLower: ReadonlySet<string>,
  now = Date.now(),
): void {
  if (!llmsPayload || typeof llmsPayload !== 'object' || allowedOriginsLower.size === 0) return;
  const obj = llmsPayload as {
    llmsTxtUrl?: unknown;
    companionMdUrl?: unknown;
    matchedEntry?: { url?: unknown };
    relatedLinks?: Array<{ url?: unknown }>;
  };
  let effectiveOrigin = '';
  if (typeof obj.llmsTxtUrl === 'string') {
    try {
      const lu = new URL(obj.llmsTxtUrl);
      const lo = lu.origin.toLowerCase();
      if (
        lu.protocol === 'https:' &&
        !lu.username &&
        !lu.password &&
        (!lu.port || lu.port === '443') &&
        (lu.pathname === '/llms.txt' || lu.pathname === '/.well-known/llms.txt') &&
        allowedOriginsLower.has(lo)
      ) {
        effectiveOrigin = lo;
      }
    } catch {
      effectiveOrigin = '';
    }
  }
  if (!effectiveOrigin) {
    effectiveOrigin = allowedOriginsLower.values().next().value ?? '';
  }
  const recordIfSameOrigin = (urlVal: unknown): void => {
    if (typeof urlVal === 'string' && isSameHttpsOriginAs(urlVal, effectiveOrigin)) {
      recordCompanionMdUrl(urlVal, now);
    }
  };
  recordIfSameOrigin(obj.companionMdUrl);
  recordIfSameOrigin(obj.matchedEntry?.url);
  if (Array.isArray(obj.relatedLinks)) {
    for (const rel of obj.relatedLinks) {
      recordIfSameOrigin(rel?.url);
    }
  }
}

export function parseLlmsTxt(
  raw: string,
  sourceUrl: string,
  options?: { recordCompanionCache?: boolean },
): ParsedLlmsTxt | null {
  const res = callCoreWasm<{ ok: boolean; doc?: ParsedLlmsTxt }>('parse_llms_txt', {
    raw: String(raw ?? ''),
    sourceUrl: String(sourceUrl ?? ''),
  });
  if (!res.ok || !res.doc) return null;
  if (options?.recordCompanionCache !== false) {
    let sourceOriginLower = '';
    try {
      const su = new URL(sourceUrl);
      if (su.protocol === 'https:' && !su.username && !su.password && (!su.port || su.port === '443')) {
        sourceOriginLower = su.origin.toLowerCase();
      }
    } catch {
      sourceOriginLower = '';
    }
    if (sourceOriginLower) {
      for (const link of res.doc.links ?? []) {
        if (link.url.toLowerCase().endsWith('.md') && isSameHttpsOriginAs(link.url, sourceOriginLower)) {
          recordCompanionMdUrl(link.url);
        }
      }
    }
  }
  return {
    sourceUrl: res.doc.sourceUrl || sourceUrl,
    ...(res.doc.title ? { title: res.doc.title } : {}),
    ...(res.doc.summary ? { summary: res.doc.summary } : {}),
    ...(res.doc.fullTxtUrl ? { fullTxtUrl: res.doc.fullTxtUrl } : {}),
    links: res.doc.links ?? [],
  };
}

const SKIP_SPECULATIVE_LLMS_HOSTS = new Set([
  // Wayback snapshots: /llms.txt here is the archive's own, never the archived site's, and each probe is paced.
  'web.archive.org',
  'news.ycombinator.com',
  'npmjs.com',
  'www.npmjs.com',
  'registry.npmjs.org',
  'crates.io',
  'www.crates.io',
  'rubygems.org',
  'www.rubygems.org',
  'packagist.org',
  'www.packagist.org',
  'hex.pm',
  'www.hex.pm',
  'pypi.org',
  'www.pypi.org',
  'huggingface.co',
  'www.huggingface.co',
  'arxiv.org',
  'export.arxiv.org',
  'github.com',
  'gist.github.com',
  'raw.githubusercontent.com',
  'gitlab.com',
  'codeberg.org',
  'gitea.com',
  'lobste.rs',
  'bsky.app',
  'public.api.bsky.app',
  'stackoverflow.com',
  'www.stackoverflow.com',
  'serverfault.com',
  'superuser.com',
  'askubuntu.com',
  'datatracker.ietf.org',
  'rfc-editor.org',
  'www.rfc-editor.org',
  'pubmed.ncbi.nlm.nih.gov',
  'pmc.ncbi.nlm.nih.gov',
  'dev.to',
  'www.dev.to',
  'youtube.com',
  'www.youtube.com',
  'm.youtube.com',
  'youtu.be',
]);

const ORIGIN_LLMS_ABSENT_TTL_MS = 30 * 60_000;
const MAX_ORIGIN_LLMS_CACHE_ENTRIES = 512;
const originLlmsAbsentCache = new Map<string, number>();

export function resetOriginLlmsCacheForTests(): void {
  originLlmsAbsentCache.clear();
}

export function recordOriginLlmsAbsent(origin: string, now = Date.now()): void {
  if (!origin) return;
  if (originLlmsAbsentCache.size >= MAX_ORIGIN_LLMS_CACHE_ENTRIES && !originLlmsAbsentCache.has(origin)) {
    const oldest = originLlmsAbsentCache.keys().next().value;
    if (oldest !== undefined) originLlmsAbsentCache.delete(oldest);
  }
  originLlmsAbsentCache.set(origin.toLowerCase(), now + ORIGIN_LLMS_ABSENT_TTL_MS);
}

function isOriginLlmsKnownAbsent(origin: string, now = Date.now()): boolean {
  const key = origin.toLowerCase();
  const exp = originLlmsAbsentCache.get(key);
  if (exp === undefined) return false;
  if (now >= exp) {
    originLlmsAbsentCache.delete(key);
    return false;
  }
  return true;
}

export function shouldAutoProbeOriginLlms(u: URL, now = Date.now()): boolean {
  const host = u.hostname.toLowerCase();
  if (
    SKIP_SPECULATIVE_LLMS_HOSTS.has(host) ||
    host.endsWith('.wikipedia.org') ||
    host.endsWith('.wikimedia.org') ||
    host.endsWith('.reddit.com') ||
    host === 'reddit.com'
  ) {
    return false;
  }
  if (isOriginLlmsKnownAbsent(u.origin, now)) {
    return false;
  }
  const path = u.pathname.toLowerCase();
  if (
    /\.(?:json|ipynb|xml|rss|atom|pdf|vcf|vcard|ics|csv|tsv|patch|diff|toml|yaml|yml|py|rs|go|ts|tsx|js|jsx|sh|sql|txt|md)(?:$|\.)/.test(
      path,
    ) ||
    /\/(?:rss|feed|atom)\/?$/.test(path)
  ) {
    return false;
  }
  return true;
}
