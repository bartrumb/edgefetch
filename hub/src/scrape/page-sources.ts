/** Sources inside or next to the page that can say more than its visible HTML. */

import { buildDetectOnlyErrorResponse, extractDetectOnlyJsonLdDoc } from '../detect-only';
import { tryFetchCmsAutoTwin } from '../extractors/cms-twins';
import { extractUniversalSchemaOrg, inspectRawSchemaOrgJsonLdLinear } from '../extractors/schema-org';
import { enrichCpscRecallFromSaferProducts } from '../extractors/twin-companions';
import { extractInertiaPagePropsLinear } from '../framework-detect';
import { extractJobPostingJsonLd, formatJobPostingHeaderMarkdown, inspectRawJobPostingJsonLdLinear } from '../jobs';
import { setActiveSpanAttribute } from '../otel';
import { validatePublicHttpsTargetUrl } from '../overflow';
import { isTrustedTwinRedirectUrl } from '../twin-transport';
import { recoverSsrHydrationContent } from '../waf';
import { isWikipediaHost, parseWikipediaArticleUrl } from '../wikipedia';
import { deleteOptionsScrapeCacheIfNoCache } from './cache';
import type { FetchPlan } from './fetch-plan';
import { formatInertiaPagePropsToMarkdown } from './html-document';
import type { PageDocuments } from './page-documents';
import type { FetchedPage } from './page-fetch';
import type { ScrapeRequest } from './request';
import { countTextWords } from './text';
import type { ScrapeReply } from './types';

export async function readSchemaOrg(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<ScrapeReply | null> {
  const {
    hasCustomContentScoping,
    detectOnlyJsonLdOnly,
    detectOnlyHit,
    activeTracer,
    isPrivateScrape,
    checkPromptInjection,
  } = request;
  const { htmlFragToMd } = plan;
  // Schema.org JSON-LD (`FAQPage`, `QAPage`, `DiscussionForumPosting`, `ItemList`, `Article`, `Event`, `SoftwareApplication`, `Dataset`)
  docs.universalSchemaDoc =
    !docs.isAuthoritativeAdapter && !hasCustomContentScoping && page.isHtmlBody && !page.isPdfResponse && !docs.customShopifyDoc
      ? extractUniversalSchemaOrg(page.rawBodyStr, page.finalUrl, htmlFragToMd)
      : null;
  if (detectOnlyJsonLdOnly && !docs.universalSchemaDoc?.markdown && page.isHtmlBody && !page.isPdfResponse) {
    docs.universalSchemaDoc = extractDetectOnlyJsonLdDoc(page.rawBodyStr, page.finalUrl);
  }
  if (detectOnlyJsonLdOnly && detectOnlyHit && !docs.universalSchemaDoc?.markdown) {
    setActiveSpanAttribute('edgefetch.adapter_id', detectOnlyHit.adapter, activeTracer ?? undefined);
    await deleteOptionsScrapeCacheIfNoCache(request);
    return buildDetectOnlyErrorResponse(detectOnlyHit, isPrivateScrape);
  }
  docs.rawSchemaOrgPiStrings =
    checkPromptInjection && page.isHtmlBody && /ld(?:\+|&#x2b;|&#43;)json/i.test(page.rawBodyStr)
      ? inspectRawSchemaOrgJsonLdLinear(page.rawBodyStr)
      : '';
  docs.initialExtractedWords = countTextWords(page.extracted?.markdown ?? '');
  docs.hydratedFromUniversalSchema = Boolean(
    docs.universalSchemaDoc?.markdown &&
      (detectOnlyJsonLdOnly ||
        (!page.extracted?.extractorId &&
          ((docs.initialExtractedWords < 80 && countTextWords(docs.universalSchemaDoc.markdown) >= Math.max(25, docs.initialExtractedWords * 2)) ||
            (docs.initialExtractedWords < 120 &&
              (docs.universalSchemaDoc.schemaType === 'FAQPage' ||
                docs.universalSchemaDoc.schemaType === 'QAPage' ||
                docs.universalSchemaDoc.schemaType === 'DiscussionForumPosting' ||
                (docs.universalSchemaDoc.records && docs.universalSchemaDoc.records.length >= 2)))))),
  );
  return null;
}

export async function fetchCmsSource(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const {
    detectOnlyJsonLdOnly,
    hasCustomContentScoping,
    needsDomForTwin,
    selfHost,
    executeHubFetch,
    target,
    site,
    source,
  } = request;
  const { effectiveRenderMode, htmlFragToMd, retentionMode, collectionId } = plan;
  // CMS twins (`wordpress-rest` `/wp-json/wp/v2/(posts|pages)/<id>` & `gatsby-page-data` `/page-data/.../page-data.json`)
  // upgrade thin CMS/SSG pages from the same HTTPS origin, respecting `robots.txt`.
  if (
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.customShopifyDoc &&
    !page.extracted?.extractorId &&
    !docs.hydratedFromUniversalSchema &&
    effectiveRenderMode !== 'always' &&
    !needsDomForTwin &&
    docs.initialExtractedWords < 120
  ) {
    docs.cmsTwinDoc = await tryFetchCmsAutoTwin({
      rawHtml: page.rawBodyStr,
      finalUrl: page.finalUrl,
      currentWordCount: docs.initialExtractedWords,
      selfHost,
      htmlToMd: htmlFragToMd,
      fetchSameOriginJson: async (epUrl, tag) => {
        const epRes = await executeHubFetch(
          target,
          JSON.stringify({
            maxSeconds: 25,
            options: { includeBody: true, respectRobots: true },
            requests: [{ id: tag, url: epUrl, kind: 'json', accept: 'application/json' }],
          }),
          site,
          `${source}:${tag}`,
          retentionMode,
          true,
          collectionId,
        );
        if (epRes.status !== 200) return '';
        const epParsed = JSON.parse(epRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const epItem = epParsed.results?.[0];
        if (!epItem || !isTrustedTwinRedirectUrl(undefined, epUrl, epItem, selfHost)) return '';
        return epItem.outcome === 'ok' && typeof epItem.body === 'string' && epItem.bodyEncoding !== 'base64'
          ? epItem.body
          : '';
      },
    });
  }
}

export async function fetchRecallSource(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const { hasCustomContentScoping, needsDomForTwin, parsedUrl } = request;
  const { effectiveRenderMode, fetchBoundedTwin, htmlFragToMd } = plan;
  if (
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.customShopifyDoc &&
    !docs.cmsTwinDoc &&
    effectiveRenderMode !== 'always' &&
    !needsDomForTwin &&
    (page.extracted?.extractorId === 'cpsc-recalls' ||
      ((docs.prelimHostLower === 'www.cpsc.gov' || docs.prelimHostLower === 'cpsc.gov') && /^\/recalls\/\d{4}\//i.test(parsedUrl.pathname)))
  ) {
    docs.cpscRecallDoc = await enrichCpscRecallFromSaferProducts({
      finalUrl: page.finalUrl,
      rawHtml: page.rawBodyStr,
      extractedMarkdown: page.extracted?.markdown,
      fetchBoundedTwin,
      htmlToMd: htmlFragToMd,
    });
  }
}

export function readSsrState(request: ScrapeRequest, plan: FetchPlan, page: FetchedPage, docs: PageDocuments): void {
  const { detectOnlyJsonLdOnly, hasCustomContentScoping } = request;
  const { htmlFragToMd } = plan;
  // SSR hydration state (`__NEXT_DATA__`, linear RSC `__next_f.push`, Nuxt 3 `devalue`, Remix, Apollo, Angular `ng-state`, Wix, Squarespace, Substack, Inertia)
  // gives both prose and homogeneous `records[]` without paying headless Chromium latency.
  // A site adapter that already emitted structured records (e.g. a commerce product from JSON-LD) is the
  // authoritative content: keyless SSR-hydration prose (site chrome, CSS, class strings) must not replace it.
  const adapterEmittedRecords = Boolean(page.extracted?.extractorId && page.extracted.records && page.extracted.records.length > 0);
  if (!docs.isAuthoritativeAdapter && !detectOnlyJsonLdOnly && !hasCustomContentScoping && page.isHtmlBody && !page.isPdfResponse && !docs.customShopifyDoc && !docs.cmsTwinDoc && !docs.hydratedFromUniversalSchema) {
    if (page.extracted?.inertiaHydrated && page.extracted.markdown.trim()) {
      docs.ssrHydrated = {
        ...(page.extracted.title ? { title: page.extracted.title } : {}),
        ...(page.extracted.description ? { description: page.extracted.description } : {}),
        markdown: page.extracted.markdown,
        framework: 'inertia',
      };
    } else if (!adapterEmittedRecords && (docs.initialExtractedWords < 80 || (!page.extracted?.records && docs.initialExtractedWords < 120))) {
      const candidateHydration = recoverSsrHydrationContent(page.rawBodyStr, page.finalUrl, htmlFragToMd);
      if (
        candidateHydration &&
        ((docs.initialExtractedWords < 80 && countTextWords(candidateHydration.markdown) > docs.initialExtractedWords * 2) ||
          (candidateHydration.records && candidateHydration.records.length >= 3 && docs.initialExtractedWords < 120))
      ) {
        docs.ssrHydrated = candidateHydration;
      } else if (
        docs.initialExtractedWords < 50 &&
        (page.rawBodyStr.includes('data-page="{&quot;component&quot;') || page.rawBodyStr.includes("data-page='{\"component\""))
      ) {
        const inertiaPage = extractInertiaPagePropsLinear(page.rawBodyStr);
        const inertiaDoc = inertiaPage ? formatInertiaPagePropsToMarkdown(inertiaPage, page.finalUrl, htmlFragToMd) : null;
        if (inertiaDoc && inertiaDoc.markdown.trim()) {
          docs.ssrHydrated = {
            ...(inertiaDoc.title ? { title: inertiaDoc.title } : {}),
            ...(inertiaDoc.description ? { description: inertiaDoc.description } : {}),
            markdown: inertiaDoc.markdown,
            framework: 'inertia',
          };
        }
      }
    }
  }
}

export function resolveCanonicalUrl(page: FetchedPage, docs: PageDocuments): void {
  if (page.extracted?.canonicalUrl) {
    const canonVal = validatePublicHttpsTargetUrl(page.extracted.canonicalUrl);
    if (canonVal.ok) {
      docs.safeCanonicalUrl = canonVal.url.toString();
      try {
        const finalHostLower = new URL(page.finalUrl).hostname.toLowerCase();
        const finalHostNorm = finalHostLower.replace(/^www\./, '');
        const canonHostNorm = canonVal.url.hostname.toLowerCase().replace(/^www\./, '');
        if (canonHostNorm && finalHostNorm && canonHostNorm !== finalHostNorm) {
          docs.crossOriginCanonical = true;
        } else if (isWikipediaHost(finalHostLower)) {
          // MediaWiki resolves internal `#REDIRECT [[Target]]` pages (e.g. `/wiki/HTTP2` -> `/wiki/HTTP/2`)
          // via HTTP 200 + `<link rel="canonical" href="https://<lang>.wikipedia.org/wiki/HTTP/2">`.
          const canonWiki = parseWikipediaArticleUrl(docs.safeCanonicalUrl);
          if (canonWiki && canonWiki.host === finalHostLower) {
            page.finalUrl = canonWiki.canonicalUrl;
          }
        }
      } catch {
        // ignore
      }
    }
  }
}

export function readJobPosting(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): void {
  const { checkPromptInjection, hasCustomContentScoping } = request;
  const { htmlFragToMd } = plan;
  // Hydrate thin ATS / Workday SPA HTML shells directly from `<script type="application/ld+json">` `JobPosting`
  // when present (e.g. when Workday CXS `/wday/cxs/.../job/...` returned 403 on a locale/slug variant), avoiding a headless browser.
  const shouldInspectJobPostingJsonLd =
    page.isHtmlBody &&
    (checkPromptInjection ||
      (!docs.isAuthoritativeAdapter && !hasCustomContentScoping && !docs.customShopifyDoc && !docs.ssrHydrated && countTextWords(page.extracted?.markdown ?? '') < 50)) &&
    /JobPosting/i.test(page.rawBodyStr);
  const rawJobLdInspection = shouldInspectJobPostingJsonLd
    ? inspectRawJobPostingJsonLdLinear(page.rawBodyStr)
    : { descriptionHtml: '', rawDecodedStringsForPiCheck: '' };
  docs.rawJsonLdStringsForPiCheck = checkPromptInjection ? rawJobLdInspection.rawDecodedStringsForPiCheck : '';
  if (
    !docs.isAuthoritativeAdapter &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !docs.customShopifyDoc &&
    !docs.ssrHydrated &&
    countTextWords(page.extracted?.markdown ?? '') < 50 &&
    /JobPosting/i.test(page.rawBodyStr)
  ) {
    const preJp = extractJobPostingJsonLd(page.rawBodyStr, page.finalUrl, page.extracted?.markdown ?? '');
    if (preJp?.title) {
      const ldDescHtml = rawJobLdInspection.descriptionHtml;
      const ldBodyMd = ldDescHtml ? htmlFragToMd(ldDescHtml, page.finalUrl).markdown.trim() : '';
      if (page.extracted && countTextWords(ldBodyMd) >= 20) {
        const headerMd = formatJobPostingHeaderMarkdown(preJp);
        const fullLdMd = [`# ${preJp.title}`, ...(headerMd ? [headerMd] : []), ldBodyMd].filter(Boolean).join('\n\n');
        page.extracted = {
          ...page.extracted,
          title: page.extracted.title || preJp.title,
          markdown: fullLdMd,
          text: fullLdMd,
        };
        docs.hydratedFromJobPostingJsonLd = true;
      }
    }
  }
}
