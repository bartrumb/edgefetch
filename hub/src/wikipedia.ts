/** Wikipedia articles: their addresses, and how many of them a caller may read one by one. Decided in Go (internal/extract, internal/fetchtool). */
import { callCoreWasm } from './wasm-bridge';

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

/** Counts `url` against the caller's hourly limit if it is an article. Past the limit it returns what to answer instead of the page. */
export function takeWikipediaArticle(url: string, caller: string): Record<string, unknown> | null {
  return callCoreWasm<{ refusal: Record<string, unknown> | null }>('fetch_take_article', { url, caller, nowMs: Date.now() }).refusal;
}
