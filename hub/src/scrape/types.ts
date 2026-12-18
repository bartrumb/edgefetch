/** Shapes shared by the scrape modules. */

import type { PaginationInfo } from '../extractors/registry';

export interface ScrapedImage {
  url: string;
  alt?: string;
}

export interface BrandingProfile {
  title?: string;
  description?: string;
  canonicalUrl?: string;
  favicon?: string;
  logo?: string;
  ogImage?: string;
  themeColor?: string;
  colors?: string[];
  fonts?: string[];
}

export interface LlmsLinkItem {
  section?: string;
  title: string;
  url: string;
  notes?: string;
}

export interface ParsedLlmsTxt {
  sourceUrl: string;
  title?: string;
  summary?: string;
  fullTxtUrl?: string;
  links: LlmsLinkItem[];
}

export interface ExtractedDocument {
  title?: string;
  description?: string;
  author?: string;
  publishedTime?: string;
  modifiedTime?: string;
  siteName?: string;
  wordCount?: number;
  language?: string;
  canonicalUrl?: string;
  markdownAlternateUrl?: string;
  favicon?: string;
  extractorId?: string;
  records?: Array<Record<string, unknown>>;
  preferRecordAvailability?: boolean;
  pagination?: PaginationInfo;
  total?: number;
  returned?: number;
  truncated?: boolean;
  nextCursor?: string;
  inertiaHydrated?: boolean;
  unhydratedCsrShell?: boolean;
  authoritative?: boolean;
  skipOverlayEnrichment?: boolean;
  warnings?: string[];
  markdown: string;
  text: string;
  links: string[];
  images: ScrapedImage[];
  branding: BrandingProfile;
}

export interface ScrapeRequestPayload {
  url?: unknown;
  formats?: unknown;
  onlyMainContent?: unknown;
  includeImages?: unknown;
  includeTags?: unknown;
  excludeTags?: unknown;
  maxChars?: unknown;
  defaultMaxChars?: unknown;
  maxAgeMs?: unknown;
  maxAge?: unknown;
  discoverLlmsTxt?: unknown;
  preferOriginMarkdown?: unknown;
  redactPii?: unknown;
  checkPromptInjection?: unknown;
  query?: unknown;
  jsonFilter?: unknown;
  headers?: unknown;
  renderMode?: unknown;
  blockTrackers?: unknown;
  mobile?: unknown;
  location?: unknown;
  actions?: unknown;
  parsers?: unknown;
  llm?: unknown;
  waitForMs?: unknown;
  waitFor?: unknown;
  timeout?: unknown;
  waitSelector?: unknown;
  maxPages?: unknown;
  ocr?: unknown;
  waybackFallback?: unknown;
  spaFallback?: unknown;
  noCache?: unknown;
  ephemeral?: unknown;
  atsLiteBoard?: unknown;
  allowPageKeyTwins?: unknown;
  apiKeys?: unknown;
  visibility?: unknown;
  collectionId?: unknown;
  target?: unknown;
  site?: unknown;
  respectRobots?: unknown;
  robots?: unknown;
}
