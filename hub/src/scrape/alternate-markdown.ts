/** Markdown the site or its host publishes for the same page. */

import { isTrustedTwinRedirectUrl } from '../twin-transport';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import type { FetchPlan } from './fetch-plan';
import type { PageDocuments } from './page-documents';
import type { FetchedPage } from './page-fetch';
import type { ScrapeRequest } from './request';
import { makeSafeCodeFence, redactPiiText } from './text';
import { parseGitHubBlobRawTarget } from './text-formats';

async function fetchMarkdownAlternate(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
  markdownAlternateUrl: string,
): Promise<void> {
  const { executeHubFetch, target, site, source, env, selfHost, redactPii } = request;
  const { retentionMode } = plan;
  try {
    const altUrl = new URL(markdownAlternateUrl);
    const baseHost = new URL(page.finalUrl).hostname.toLowerCase();
    if (altUrl.protocol === 'https:' && altUrl.hostname.toLowerCase() === baseHost) {
      const altRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 30,
          options: { includeBody: true, respectRobots: true, maxInlineBodyBytes: MAX_WASM_INPUT_BYTES },
          requests: [{ id: 'alt-md-1', url: altUrl.toString(), kind: 'text', accept: 'text/plain' }],
        }),
        site,
        `${source}:alt-md`,
        retentionMode ?? (env.ARTIFACTS ? 'transient' : 'off'),
        true,
      );
      if (altRes.status === 200) {
        const altParsed = JSON.parse(altRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const altItem = altParsed.results?.[0];
        const altText = typeof altItem?.body === 'string' && altItem.bodyEncoding !== 'base64' ? altItem.body.trim() : '';
        if (
          altItem &&
          isTrustedTwinRedirectUrl(undefined, altUrl.toString(), altItem, selfHost) &&
          altItem.outcome === 'ok' &&
          altText.length >= 32 &&
          !/^\s*<!doctype\s+html|^\s*<html/i.test(altText)
        ) {
          docs.alternateMarkdownUrl = altUrl.toString();
          docs.alternateMarkdownBody = redactPii ? redactPiiText(altText) : altText;
        }
      }
    }
  } catch {
    // Fall back to extracted HTML Markdown if companion .md fetch fails.
  }
}

async function fetchGitHubRawFile(
  request: ScrapeRequest,
  plan: FetchPlan,
  docs: PageDocuments,
  ghBlobTarget: NonNullable<ReturnType<typeof parseGitHubBlobRawTarget>>,
): Promise<void> {
  const { executeHubFetch, target, site, source, env, selfHost, redactPii } = request;
  const { retentionMode } = plan;
  try {
    const ghRawRes = await executeHubFetch(
      target,
      JSON.stringify({
        maxSeconds: 30,
        options: {
          includeBody: true,
          respectRobots: true,
          maxBytes: MAX_WASM_INPUT_BYTES,
          maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
        },
        requests: [{ id: 'gh-raw-1', url: ghBlobTarget.rawUrl, kind: 'text', accept: 'text/plain' }],
      }),
      site,
      `${source}:github-raw`,
      retentionMode ?? (env.ARTIFACTS ? 'transient' : 'off'),
      true,
    );
    if (ghRawRes.status === 200) {
      const ghParsed = JSON.parse(ghRawRes.bodyText) as { results?: Array<Record<string, unknown>> };
      const ghItem = ghParsed.results?.[0];
      const ghBody = typeof ghItem?.body === 'string' && ghItem.bodyEncoding !== 'base64' ? ghItem.body : '';
      if (
        ghItem &&
        isTrustedTwinRedirectUrl(undefined, ghBlobTarget.rawUrl, ghItem, selfHost) &&
        ghItem.outcome === 'ok' &&
        ghBody.trim().length > 0 &&
        !/^\s*<!doctype\s+html|^\s*<html/i.test(ghBody)
      ) {
        docs.alternateMarkdownUrl = ghBlobTarget.rawUrl;
        const cleanGhBody = redactPii ? redactPiiText(ghBody) : ghBody;
        docs.alternateMarkdownBody =
          ghBlobTarget.isMarkdown
          ? cleanGhBody
          : `# ${ghBlobTarget.repoSlug}/${ghBlobTarget.filePath}\n\n${makeSafeCodeFence(cleanGhBody, ghBlobTarget.fenceLang)}`;
      }
    }
  } catch {
    // Fall back to HTML extraction if raw.githubusercontent.com fetch fails.
  }
}

export async function findAlternateMarkdown(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const { discoverLlmsTxt, needsLiveHtml, hasCustomContentScoping, redactPii } = request;
  const { renderMode } = plan;
  const itemLlmsMeta =
    page.item.llms && typeof page.item.llms === 'object'
      ? (page.item.llms as { usedCompanionMd?: unknown; companionMdUrl?: unknown })
      : undefined;
  docs.goCompanionMd =
    discoverLlmsTxt &&
    !needsLiveHtml &&
    !hasCustomContentScoping &&
    renderMode !== 'always' &&
    itemLlmsMeta?.usedCompanionMd === true &&
    typeof page.item.markdown === 'string' &&
    page.item.markdown.trim().length >= 32 &&
    !/^\s*<!doctype\s+html|^\s*<html/i.test(page.item.markdown)
      ? page.item.markdown.trim()
      : undefined;

  const ghBlobTarget =
    page.isHtmlBody && !docs.goCompanionMd && !needsLiveHtml && !hasCustomContentScoping && renderMode !== 'always' ? parseGitHubBlobRawTarget(page.finalUrl) : null;
  if (docs.goCompanionMd) {
    docs.alternateMarkdownBody = redactPii ? redactPiiText(docs.goCompanionMd) : docs.goCompanionMd;
    if (typeof itemLlmsMeta?.companionMdUrl === 'string' && itemLlmsMeta.companionMdUrl) {
      docs.alternateMarkdownUrl = itemLlmsMeta.companionMdUrl;
    } else if (page.extracted?.markdownAlternateUrl) {
      docs.alternateMarkdownUrl = page.extracted.markdownAlternateUrl;
    }
  } else if (ghBlobTarget) {
    await fetchGitHubRawFile(request, plan, docs, ghBlobTarget);
  } else if (page.isHtmlBody && discoverLlmsTxt && page.extracted?.markdownAlternateUrl && !needsLiveHtml && !hasCustomContentScoping && renderMode !== 'always') {
    await fetchMarkdownAlternate(request, plan, page, docs, page.extracted.markdownAlternateUrl);
  }
}

export function creditSourceUrl(docs: PageDocuments): void {
  if (docs.platformCompanionUrl && !docs.alternateMarkdownUrl) {
    docs.alternateMarkdownUrl = docs.platformCompanionUrl;
  } else if (docs.cmsTwinDoc && !docs.alternateMarkdownUrl) {
    docs.alternateMarkdownUrl = docs.cmsTwinDoc.twinUrl;
  } else if (docs.cpscRecallDoc && !docs.alternateMarkdownUrl) {
    docs.alternateMarkdownUrl = docs.cpscRecallDoc.twinUrl;
  }
}
