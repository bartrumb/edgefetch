// Test support: not part of the Worker.
import { callCoreWasm } from '../../src/wasm-bridge';
import { isWikipediaHost } from '../../src/wikipedia.ts';

export function isWikimediaHost(rawHost: string): boolean {
  return callCoreWasm<{ isWikimedia: boolean }>('wiki_host_info', { host: String(rawHost ?? '') }).isWikimedia;
}

export function extractWikipediaLangFromHost(rawHost: string): string | null {
  const lang = callCoreWasm<{ lang: string }>('wiki_host_info', { host: String(rawHost ?? '') }).lang;
  return lang || null;
}

export function normalizeWikipediaLang(rawLang: unknown, fallback = 'en'): string {
  const s = typeof rawLang === 'string' ? rawLang.trim().toLowerCase() : '';
  if (/^[a-z]{2,12}(?:-[a-z0-9]{1,12}){0,2}$/.test(s)) {
    const isWiki = isWikipediaHost(`${s}.wikipedia.org`);
    if (isWiki) return s;
  }
  return fallback.trim().toLowerCase() || 'en';
}

export function isDisallowedWikipediaTitle(decodedTitle: string): boolean {
  return callCoreWasm<{ disallowed: boolean }>('wiki_is_disallowed_title', {
    title: String(decodedTitle ?? ''),
  }).disallowed;
}

export function buildWikipediaDirectTitleGuessUrl(rawQuery: string, lang = 'en'): string | null {
  const url = callCoreWasm<{ url: string }>('wiki_title_guess', {
    query: String(rawQuery ?? ''),
    lang: normalizeWikipediaLang(lang, 'en'),
  }).url;
  return url || null;
}
