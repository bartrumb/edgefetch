/** Reads a page again in a real browser when its HTML holds almost no text. */

import { distillCapturedJsonResponses } from '../extractors/framework-hydration';
import { extractUniversalSchemaOrg, inspectRawSchemaOrgJsonLdLinear } from '../extractors/schema-org';
import { inspectRawJobPostingJsonLdLinear, isThinScriptedPage } from '../jobs';
import { resolveValidatedFinalUrl } from '../overflow';
import { classifyContentState, hasExternalOrWidgetIframeLinear } from '../waf';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import type { FetchPlan } from './fetch-plan';
import { extractHtmlDocument } from './html-document';
import type { PageDocuments } from './page-documents';
import { recordItemBypassOnSpan, type FetchedPage } from './page-fetch';
import { sanitizeNodeSuppliedUrls } from './records';
import type { ScrapeRequest } from './request';
import { countTextWords } from './text';
import type { AdapterAttempts } from './types';

export async function renderThinPage(
  request: ScrapeRequest,
  plan: FetchPlan,
  adapters: AdapterAttempts,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const { atsSpec, effectiveRenderMode, agentFormats, retentionMode, collectionId, htmlFragToMd } = plan;
  const {
    detectOnlyJsonLdOnly,
    normalizedUrl,
    now,
    executeHubFetch,
    blockTrackersOpt,
    acceptLanguageOpt,
    mergedHeaders,
    onlyMainContent,
    redactPii,
    payload,
    site,
    source,
    params,
    selfHost,
    includeImages,
    includeTags,
    excludeTags,
    hasCustomContentScoping,
    checkPromptInjection,
  } = request;
  const { registryTwin } = adapters;
  // Switch to a browser when a `<script>`-bearing or thin external/widget `<iframe>` (e.g. `#icims_content_iframe`) HTML page yields < 80 words.
  // Not for closed ATS job postings (e.g. Greenhouse `?error=true` redirects or Workday shells missing JobPosting JSON-LD).
  const isDeadWorkdayJobShell =
    atsSpec?.id === 'workday-job' &&
    !docs.hydratedFromJobPostingJsonLd &&
    countTextWords(page.extracted?.markdown ?? '') < 20 &&
    !/JobPosting/i.test(page.rawBodyStr);
  const hasThinExternalIframe =
    !docs.isAuthoritativeAdapter && page.isHtmlBody && !docs.customShopifyDoc && countTextWords(page.extracted?.markdown ?? '') < 50 && hasExternalOrWidgetIframeLinear(page.rawBodyStr).found;
  // A challenge page never reaches this point (`classifyOkPageChallenge` catches it), but content-state knows more transient pages
  // (maintenance, "try again later"); a browser cannot help with those or with a closed posting.
  if (
    !docs.isAuthoritativeAdapter &&
    !detectOnlyJsonLdOnly &&
    registryTwin?.id !== 'walmart' &&
    page.isHtmlBody &&
    !docs.customShopifyDoc &&
    !docs.cmsTwinDoc &&
    !docs.cpscRecallDoc &&
    !docs.hydratedFromUniversalSchema &&
    !docs.ssrHydrated &&
    !docs.hydratedFromJobPostingJsonLd &&
    !docs.ytWatchStaticMeta &&
    !page.extracted?.extractorId &&
    !isDeadWorkdayJobShell &&
    effectiveRenderMode === 'auto' &&
    page.item.rendered !== true &&
    (isThinScriptedPage(page.rawBodyStr, page.extracted?.markdown ?? '') || hasThinExternalIframe) &&
    !['closed_posting', 'temporarily_unavailable'].includes(
      classifyContentState({
        status: typeof page.item.status === 'number' ? page.item.status : 200,
        url: normalizedUrl,
        finalUrl: page.finalUrl,
        title: page.extracted?.title,
        markdown: page.extracted?.markdown ?? '',
        rawHtml: page.rawBodyStr,
        rendered: false,
        nowMs: now,
      }).state,
    )
  ) {
    try {
      const autoBrowserRes = await executeHubFetch(
        'agent',
        JSON.stringify({
          maxSeconds: 45,
          options: {
            includeBody: true,
            respectRobots: true,
            maxBytes: 16 * 1024 * 1024,
            maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
            timeoutMs: 40_000,
          },
          requests: [
            {
              id: 'auto-render-1',
              url: page.finalUrl,
              kind: 'render',
              renderMode: 'always',
              ...(blockTrackersOpt !== undefined ? { blockTrackers: blockTrackersOpt } : {}),
              ...(acceptLanguageOpt ? { acceptLanguage: acceptLanguageOpt } : {}),
              ...(Object.keys(mergedHeaders).length > 0 ? { headers: mergedHeaders } : {}),
              formats: agentFormats,
              onlyMainContent,
              redactPii,
              waitForMs:
                typeof payload.waitForMs === 'number' && Number.isFinite(payload.waitForMs)
                  ? Math.min(15_000, Math.max(0, Math.floor(payload.waitForMs)))
                  : 1_800,
              ...(typeof payload.waitSelector === 'string' && payload.waitSelector.trim()
                ? { waitSelector: payload.waitSelector.trim().slice(0, 200) }
                : {}),
            },
          ],
        }),
        site,
        `${source}:browser-auto`,
        retentionMode,
        true,
        collectionId,
      );
      const autoBrowserFetchNow = params.now ?? Date.now();
      if (autoBrowserRes.status === 200) {
        const autoParsed = JSON.parse(autoBrowserRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const autoItem = autoParsed.results?.[0];
        const autoHtml = typeof autoItem?.body === 'string' && autoItem.bodyEncoding !== 'base64' ? autoItem.body : '';
        if (autoItem?.outcome === 'ok' && autoHtml) {
          const autoFinalUrl = resolveValidatedFinalUrl(autoItem.finalUrl, page.finalUrl, selfHost);
          const autoExtracted = extractHtmlDocument(autoHtml, {
            baseUrl: autoFinalUrl,
            onlyMainContent,
            redactPii,
            includeImages,
            ...(includeTags.length > 0 ? { includeTags } : {}),
            ...(excludeTags.length > 0 ? { excludeTags } : {}),
          });
          const hasAutoCapturedJson = Array.isArray(autoItem.capturedJson) && autoItem.capturedJson.length > 0;
          if (countTextWords(autoExtracted.markdown) > countTextWords(page.extracted?.markdown ?? '') || hasAutoCapturedJson) {
            page.fetchResUsed = autoBrowserRes;
            page.item = sanitizeNodeSuppliedUrls({ ...autoItem, contentType: 'text/html; charset=utf-8' }, autoFinalUrl);
            recordItemBypassOnSpan(request, page.item);
            page.postFetchNow = autoBrowserFetchNow;
            page.rawBodyStr = autoHtml;
            page.finalUrl = autoFinalUrl;
            page.isHtmlBody = true;
            page.extracted = autoExtracted;
            page.renderedViaOut = 'browser-auto';
            if (!hasCustomContentScoping && !docs.universalSchemaDoc && /ld(?:\+|&#x2b;|&#43;)json/i.test(autoHtml)) {
              docs.universalSchemaDoc = extractUniversalSchemaOrg(autoHtml, autoFinalUrl, htmlFragToMd);
            }
            if (checkPromptInjection && /ld(?:\+|&#x2b;|&#43;)json/i.test(autoHtml)) {
              const autoSchemaPi = inspectRawSchemaOrgJsonLdLinear(autoHtml);
              if (autoSchemaPi) {
                docs.rawSchemaOrgPiStrings = [docs.rawSchemaOrgPiStrings, autoSchemaPi].filter(Boolean).join('\n');
              }
            }
            if (checkPromptInjection && /JobPosting/i.test(autoHtml)) {
              const autoJobPi = inspectRawJobPostingJsonLdLinear(autoHtml).rawDecodedStringsForPiCheck;
              if (autoJobPi) {
                docs.rawJsonLdStringsForPiCheck = [docs.rawJsonLdStringsForPiCheck, autoJobPi].filter(Boolean).join('\n');
              }
            }
          }
        }
      } else if (
        autoBrowserRes.status === 503 ||
        autoBrowserRes.bodyText.includes('browser_worker_required') ||
        autoBrowserRes.bodyText.includes('fat_agent_required')
      ) {
        docs.autoBrowserUnavailable = true;
      }
    } catch {
      // Gracefully keep static HTML extraction when no `browser-v1` agent is connected.
    }
  }
}

export function distillCapturedJson(request: ScrapeRequest, page: FetchedPage, docs: PageDocuments): void {
  const { hasCustomContentScoping } = request;
  // Distill same-origin `200 OK` `application/json` XHR/Fetch payloads captured during browser rendering.
  docs.cdpJsonDistilled =
    !hasCustomContentScoping && Array.isArray(page.item.capturedJson) && page.item.capturedJson.length > 0
      ? distillCapturedJsonResponses(page.item.capturedJson, page.finalUrl)
      : null;
}
