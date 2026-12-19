/** The addresses of Wikipedia articles, read in Go (internal/extract). */
import { callCoreWasm } from './wasm-bridge';

export interface ParsedWikipediaArticle {
  canonicalUrl: string;
  host: string;
  lang: string;
  title: string;
  canonicalTitle?: string;
}

export function parseWikipediaArticleUrl(rawUrl: string): ParsedWikipediaArticle | null {
  return callCoreWasm<{ article: ParsedWikipediaArticle | null }>('wiki_parse_url', {
    url: String(rawUrl ?? ''),
  }).article;
}
