/** The sources a page can be read from besides its plain HTML. */

import type { CmsAutoTwinResult } from '../extractors/cms-twins';
import type { HydratedFrameworkStateResult } from '../extractors/framework-hydration';
import type { TwinFormattedDoc } from '../extractors/registry';
import type { UniversalSchemaOrgResult } from '../extractors/schema-org';
import { enrichCpscRecallFromSaferProducts } from '../extractors/twin-companions';
import { extractYouTubeWatchMetadataFromHtml } from './html-document';
import { readYouTubeWatchPage } from './page-extract';
import type { FetchedPage } from './page-fetch';

/** Better sources found for the page than its plain HTML. The Markdown step picks the best one. */
export interface PageDocuments {
  /** The site extractor read the page fully, so no other source may replace it. */
  isAuthoritativeAdapter: boolean;
  skipOverlayEnrichment: boolean;
  prelimHostLower: string;
  prelimUrlObj: URL | null;
  ytWatchStaticMeta: ReturnType<typeof extractYouTubeWatchMetadataFromHtml>;
  /** A shop platform's own record of the product or collection (any platform, not only Shopify). */
  customShopifyDoc: TwinFormattedDoc | null;
  customCommerceId: string | null;
  /** `customShopifyDoc` came from the shop's API, not from the HTML. */
  customCommerceLiveTwin: boolean;
  platformCompanionUrl: string | undefined;
  universalSchemaDoc: UniversalSchemaOrgResult | null;
  hydratedFromUniversalSchema: boolean;
  /** Decoded JSON-LD text, for the prompt-injection check. */
  rawSchemaOrgPiStrings: string;
  initialExtractedWords: number;
  cmsTwinDoc: CmsAutoTwinResult | null;
  cpscRecallDoc: Awaited<ReturnType<typeof enrichCpscRecallFromSaferProducts>>;
  ssrHydrated: HydratedFrameworkStateResult | null;
  safeCanonicalUrl: string | undefined;
  crossOriginCanonical: boolean;
  hydratedFromJobPostingJsonLd: boolean;
  /** Decoded JobPosting text, for the prompt-injection check. */
  rawJsonLdStringsForPiCheck: string;
  /** The page needed a browser and no node had one. */
  autoBrowserUnavailable: boolean;
  cdpJsonDistilled: HydratedFrameworkStateResult | null;
  /** The companion `.md` the node already fetched. */
  goCompanionMd: string | undefined;
  alternateMarkdownUrl: string | undefined;
  alternateMarkdownBody: string | undefined;
}

function emptyPageDocuments(): PageDocuments {
  return {
    isAuthoritativeAdapter: false,
    skipOverlayEnrichment: false,
    prelimHostLower: '',
    prelimUrlObj: null,
    ytWatchStaticMeta: null,
    customShopifyDoc: null,
    customCommerceId: null,
    customCommerceLiveTwin: false,
    platformCompanionUrl: undefined,
    universalSchemaDoc: null,
    hydratedFromUniversalSchema: false,
    rawSchemaOrgPiStrings: '',
    initialExtractedWords: 0,
    cmsTwinDoc: null,
    cpscRecallDoc: null,
    ssrHydrated: null,
    safeCanonicalUrl: undefined,
    crossOriginCanonical: false,
    hydratedFromJobPostingJsonLd: false,
    rawJsonLdStringsForPiCheck: '',
    autoBrowserUnavailable: false,
    cdpJsonDistilled: null,
    goCompanionMd: undefined,
    alternateMarkdownUrl: undefined,
    alternateMarkdownBody: undefined,
  };
}

export function startPageDocuments(page: FetchedPage): PageDocuments {
  const docs = emptyPageDocuments();
  readYouTubeWatchPage(page, docs);

  docs.isAuthoritativeAdapter = Boolean(page.extracted?.authoritative);
  docs.skipOverlayEnrichment = Boolean(page.extracted?.skipOverlayEnrichment);
  return docs;
}
