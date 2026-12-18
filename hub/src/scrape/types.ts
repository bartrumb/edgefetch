/** Shapes shared by the scrape modules. */

import type { ApiKeyVaultStore } from '../api-keys';
import type { PaginationInfo } from '../extractors/registry';
import type { SiteExtractorTwin } from '../extractors/types';
import type { McpVaultStore } from '../mcp-vault';
import type { RequestTracer, TraceContext } from '../otel';
import type { ArtifactRetention, OptionalStorageBindings } from '../storage';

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

/** One reply of a scrape step, as `executeScrapeCall` returns it. */
export type ScrapeReply = { status: number; body: Record<string, unknown>; via: string; retryAfter?: string };

/** What a step that may end the scrape returns: a finished reply, or the values the next steps need. */
export type StepOutcome<T> = { reply: ScrapeReply } | (T & { reply?: undefined });

/** The hub dispatcher's answer to one fetch job. */
export type HubFetchReply = { status: number; via: string; bodyText: string; retryAfter?: string };

/** Sends a fetch job to a node. */
export type ExecuteHubFetch = (
  target: 'auto' | 'agent',
  body: string,
  site?: string,
  source?: string,
  artifactRetention?: ArtifactRetention | 'off',
  hydrateInline?: boolean,
  collectionId?: string,
) => Promise<HubFetchReply>;

export interface ScrapeCallParams {
  payload: ScrapeRequestPayload;
  env: OptionalStorageBindings;
  executeHubFetch: ExecuteHubFetch;
  source?: string;
  selfHost?: string;
  userId?: string;
  now?: number;
  sleepFn?: (ms: number) => Promise<void>;
  tracer?: RequestTracer | TraceContext;
  apiKeyVaultStore?: ApiKeyVaultStore;
  mcpVaultStore?: McpVaultStore;
  webSocketFactory?: (wssUrl: string) => WebSocket;
}

/** What the job-board and adapter steps leave behind when the page itself is still needed. */
export interface AdapterAttempts {
  /** The reply of an adapter fetch that stands in for the page fetch: the page itself, or a final bot challenge. */
  reusedTwinFetchRes: HubFetchReply | null;
  registryTwin: SiteExtractorTwin | null;
  /** Why the adapter's own source failed (empty when it worked, or when the route simply did not apply to this page). */
  registryTwinFailure: string;
}
