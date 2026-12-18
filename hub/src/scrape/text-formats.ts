/** Markdown for non-HTML text responses: feeds, calendars, patches, tables, notebooks, OpenAPI and JSON. */

import { callCoreWasm, callCoreWasmRaw } from '../wasm-bridge';
import { encodeBytesToBase64, safeDecodeURIComponent, SCRAPE_UTF8_ENCODER } from './text';

export function extractPdfTitle(md: string, urlStr?: string): string | undefined {
  const title = callCoreWasm<{ title: string }>('extract_pdf_title', {
    md: String(md ?? ''),
    url: urlStr ?? '',
  }).title;
  return title || undefined;
}

export function formatVcardToMarkdown(raw: string): { title?: string; markdown: string } {
  const doc = callCoreWasmRaw<{ doc: { title?: string; markdown: string } | null }>(
    'format_payload',
    { kind: 'vcard' },
    String(raw ?? ''),
  ).doc;
  return {
    ...(doc?.title ? { title: doc.title } : {}),
    markdown: doc?.markdown ?? '# Contact Card (vCard)',
  };
}

const CODE_EXT_LANG_MAP: Record<string, string> = {
  ts: 'ts',
  tsx: 'tsx',
  js: 'js',
  jsx: 'jsx',
  mjs: 'js',
  cjs: 'js',
  json: 'json',
  jsonc: 'jsonc',
  py: 'python',
  go: 'go',
  rs: 'rust',
  rb: 'ruby',
  java: 'java',
  kt: 'kotlin',
  cs: 'csharp',
  cpp: 'cpp',
  c: 'c',
  h: 'c',
  sh: 'bash',
  bash: 'bash',
  zsh: 'zsh',
  ps1: 'powershell',
  yml: 'yaml',
  yaml: 'yaml',
  toml: 'toml',
  sql: 'sql',
  html: 'html',
  css: 'css',
  scss: 'scss',
  xml: 'xml',
  proto: 'protobuf',
  graphql: 'graphql',
};

export function parseGitHubBlobRawTarget(urlStr: string): {
  rawUrl: string;
  repoSlug: string;
  filePath: string;
  fenceLang: string;
  isMarkdown: boolean;
} | null {
  let u: URL;
  try {
    u = new URL(urlStr);
  } catch {
    return null;
  }
  if (u.hostname.toLowerCase() !== 'github.com') return null;
  const parts = u.pathname.split('/').filter(Boolean);
  if (parts.length < 5 || parts[2] !== 'blob') return null;
  const owner = parts[0]!;
  const repo = parts[1]!;
  if (['orgs', 'settings', 'sponsors', 'users', 'login', 'marketplace'].includes(owner.toLowerCase())) {
    return null;
  }
  const restParts = parts.slice(3);
  let filePath = restParts.slice(1).join('/');
  if (restParts[0] === 'refs' && (restParts[1] === 'heads' || restParts[1] === 'tags') && restParts.length >= 4) {
    filePath = restParts.slice(3).join('/');
  }
  if (!filePath) return null;
  const baseName = filePath.split('/').pop() ?? filePath;
  const extMatch = /\.([a-z0-9]+)$/i.exec(baseName);
  const ext = extMatch?.[1]?.toLowerCase() ?? '';
  const isMarkdown = ext === 'md' || ext === 'mdx' || ext === 'markdown';
  const fenceLang =
    baseName.toLowerCase() === 'dockerfile'
      ? 'dockerfile'
      : baseName.toLowerCase() === 'makefile'
        ? 'makefile'
        : (CODE_EXT_LANG_MAP[ext] ?? ext);
  return {
    rawUrl: `https://raw.githubusercontent.com/${owner}/${repo}/${restParts.join('/')}`,
    repoSlug: `${owner}/${repo}`,
    filePath,
    fenceLang,
    isMarkdown,
  };
}

export function parseGitHubCommitPatchTarget(urlStr: string): {
  patchUrl: string;
  repoSlug: string;
  sha: string;
} | null {
  let u: URL;
  try {
    u = new URL(urlStr);
  } catch {
    return null;
  }
  if (u.hostname.toLowerCase() !== 'github.com') return null;
  const parts = u.pathname.split('/').filter(Boolean);
  if (parts.length !== 4 || parts[2] !== 'commit') return null;
  const owner = parts[0]!;
  const repo = parts[1]!;
  const sha = parts[3]!;
  if (['orgs', 'settings', 'sponsors', 'users', 'login', 'marketplace'].includes(owner.toLowerCase())) {
    return null;
  }
  if (!/^[0-9a-f]{7,40}$/i.test(sha)) return null;
  return {
    patchUrl: `https://github.com/${owner}/${repo}/commit/${sha}.patch`,
    repoSlug: `${owner}/${repo}`,
    sha,
  };
}

export function formatIcalendarToMarkdown(raw: string): { title?: string; description?: string; markdown: string } | null {
  if (!raw || !/^BEGIN:VCALENDAR\b/im.test(raw.slice(0, 512))) return null;
  const doc = callCoreWasmRaw<{ doc: { title?: string; description?: string; markdown: string } | null }>(
    'format_payload',
    { kind: 'icalendar' },
    raw,
  ).doc;
  if (!doc || !doc.markdown) return null;
  return {
    ...(doc.title ? { title: doc.title } : {}),
    ...(doc.description ? { description: doc.description } : {}),
    markdown: doc.markdown,
  };
}

export function formatGitPatchToMarkdown(
  rawBody: string,
  contentType?: unknown,
  urlStr?: string,
): { title?: string; description?: string; markdown: string } | null {
  if (!rawBody) return null;
  const ctLower = typeof contentType === 'string' ? contentType.toLowerCase() : '';
  const isPatchCt = ctLower.includes('x-patch') || ctLower.includes('x-diff');
  const isPatchUrl = Boolean(urlStr && /\.(?:patch|diff)(?:$|[?#])/i.test(urlStr));
  const normalized = rawBody.replace(/\r\n/g, '\n');
  const head = normalized.slice(0, 2_048);
  const isFormatPatch = /^From [0-9a-f]{40} /m.test(head) && /^Subject:/m.test(head) && /\ndiff --git /m.test(normalized);
  const isUnifiedDiff =
    /^diff --git a\//m.test(head) || (/^---\s+\S+/m.test(head) && /^\+\+\+\s+\S+/m.test(head) && /^@@\s+-/m.test(head));
  if (!isPatchCt && !isPatchUrl && !isFormatPatch && !isUnifiedDiff) {
    return null;
  }
  const doc = callCoreWasmRaw<{ doc: { title?: string; description?: string; markdown: string } | null }>(
    'format_payload',
    { kind: 'git_patch', url: urlStr ?? '' },
    rawBody,
  ).doc;
  if (!doc || !doc.markdown) return null;
  return {
    ...(doc.title ? { title: doc.title } : {}),
    ...(doc.description ? { description: doc.description } : {}),
    markdown: doc.markdown,
  };
}

export function formatSourceCodeUrlToMarkdown(
  rawBody: string,
  contentType?: unknown,
  urlStr?: string,
): { title: string; description?: string; markdown: string } | null {
  if (!urlStr || !rawBody) return null;
  const doc = callCoreWasmRaw<{ doc: { title?: string; description?: string; markdown: string } | null }>(
    'format_payload',
    {
      kind: 'source_code',
      url: urlStr,
      contentType: typeof contentType === 'string' ? contentType : '',
    },
    rawBody,
  ).doc;
  if (!doc || !doc.markdown) return null;
  return {
    title: doc.title || 'Source Code',
    ...(doc.description ? { description: doc.description } : {}),
    markdown: doc.markdown,
  };
}

export function formatFeedXmlToMarkdown(
  rawXml: string,
  baseUrl?: string,
): { title?: string; description?: string; markdown: string; links: string[] } | null {
  if (!rawXml || !/^\ufeff?\s*</.test(rawXml)) return null;
  const res = callCoreWasmRaw<{
    doc: { title?: string; description?: string; markdown: string } | null;
    links?: string[];
  }>(
    'format_payload',
    {
      kind: 'feed_xml',
      url: baseUrl ?? '',
    },
    rawXml,
  );
  if (!res.doc || !res.doc.markdown) return null;
  return {
    ...(res.doc.title ? { title: res.doc.title } : {}),
    ...(res.doc.description ? { description: res.doc.description } : {}),
    markdown: res.doc.markdown,
    links: res.links ?? [],
  };
}

export function formatDelimitedTableToMarkdown(
  rawBody: string,
  contentType?: unknown,
  urlStr?: string,
): {
  title?: string;
  description?: string;
  markdown: string;
  rowCount: number;
  columnCount: number;
} | null {
  const ctLower = typeof contentType === 'string' ? contentType.toLowerCase() : '';
  const isTsvCt = ctLower.includes('tab-separated-values') || ctLower.includes('text/tsv');
  const isCsvCt = ctLower.includes('text/csv') || ctLower.includes('application/csv');
  const isTsvUrl = Boolean(urlStr && /\.tsv(?:$|[?#])/i.test(urlStr));
  const isCsvUrl = Boolean(urlStr && /\.csv(?:$|[?#])/i.test(urlStr));
  if (!isCsvCt && !isTsvCt && !isCsvUrl && !isTsvUrl) {
    return null;
  }
  const sep = isTsvCt || isTsvUrl ? '\t' : ',';
  let fileLabel = '';
  if (urlStr) {
    try {
      const seg = safeDecodeURIComponent(new URL(urlStr).pathname.split('/').filter(Boolean).pop() ?? '');
      if (seg) fileLabel = seg;
    } catch {
      // ignore
    }
  }
  const doc = callCoreWasmRaw<{
    doc: {
      title?: string;
      description?: string;
      markdown: string;
      structured?: { rowCount?: number; columnCount?: number };
    } | null;
  }>(
    'format_payload',
    {
      kind: 'delimited',
      sep,
      titleHint: fileLabel,
    },
    rawBody,
  ).doc;
  if (!doc || !doc.markdown) return null;
  return {
    ...(doc.title ? { title: doc.title } : {}),
    ...(doc.description ? { description: doc.description } : {}),
    markdown: doc.markdown,
    rowCount: doc.structured?.rowCount ?? 0,
    columnCount: doc.structured?.columnCount ?? 0,
  };
}

export function detectUnsupportedBinaryPayload(params: {
  rawBody: string;
  contentType?: unknown;
  url?: string;
  bodyEncoding?: unknown;
  isPdf?: boolean;
}): string | null {
  if (params.isPdf) return null;
  const ct = typeof params.contentType === 'string' ? params.contentType.split(';')[0]!.trim().toLowerCase() : '';
  if (params.bodyEncoding === 'base64') {
    if (
      ct &&
      ((/^(?:image|audio|video|font)\//.test(ct) && ct !== 'image/svg+xml') ||
        /^application\/(?:x-)?(?:gzip|tar|gtar|zip|bzip2|xz|zstd|7z-compressed|rar|rar-compressed|octet-stream|wasm|java-archive|x-msdownload|x-executable|x-apple-diskimage|msword|vnd\.ms-|vnd\.openxmlformats)/i.test(
          ct,
        ))
    ) {
      return `Unsupported binary content-type "${ct}" for Markdown extraction`;
    }
    return `Unsupported binary payload${ct ? ` (${ct})` : ''} for Markdown extraction`;
  }
  let sampleEnd = Math.min(params.rawBody.length, 2_048);
  if (sampleEnd < params.rawBody.length && sampleEnd > 0) {
    const lastCode = params.rawBody.charCodeAt(sampleEnd - 1);
    if (lastCode >= 0xd800 && lastCode <= 0xdbff) {
      sampleEnd--;
    }
  }
  const sample = params.rawBody.slice(0, sampleEnd);
  let sampleBytes: Uint8Array;
  if (!sample.includes('\ufffd')) {
    sampleBytes = SCRAPE_UTF8_ENCODER.encode(sample);
  } else {
    // Map UTF-8 replacement char U+FFFD (`0xfffd`) to invalid high byte `0xff` so binary ratio checks trigger identically
    const parts = sample.split('\ufffd');
    const encodedParts = parts.map((p) => SCRAPE_UTF8_ENCODER.encode(p));
    let totalLen = parts.length - 1;
    for (const ep of encodedParts) totalLen += ep.byteLength;
    sampleBytes = new Uint8Array(totalLen);
    let offset = 0;
    for (let i = 0; i < encodedParts.length; i++) {
      if (i > 0) sampleBytes[offset++] = 0xff;
      const ep = encodedParts[i]!;
      sampleBytes.set(ep, offset);
      offset += ep.byteLength;
    }
  }
  const res = callCoreWasm<{ unsupported: boolean; reason?: string }>('detect_binary', {
    dataBase64: encodeBytesToBase64(sampleBytes),
    contentType: typeof params.contentType === 'string' ? params.contentType : '',
    url: params.url ?? '',
  });
  return res.unsupported ? (res.reason || 'Unsupported binary payload for Markdown extraction') : null;
}

export function formatJupyterNotebookToMarkdown(
  parsed: unknown,
  fallbackTitle?: string,
): { title?: string; description?: string; markdown: string } | null {
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
  const doc = callCoreWasmRaw<{ doc: { title?: string; description?: string; markdown: string } | null }>(
    'format_payload',
    {
      kind: 'ipynb',
      url: fallbackTitle ?? '',
    },
    JSON.stringify(parsed),
  ).doc;
  if (!doc || !doc.markdown) return null;
  const finalTitle = doc.title || fallbackTitle;
  const md = finalTitle && !doc.markdown.startsWith('# ') ? `# ${finalTitle}\n\n${doc.markdown}` : doc.markdown;
  return {
    ...(finalTitle ? { title: finalTitle } : {}),
    ...(doc.description ? { description: doc.description } : {}),
    markdown: md,
  };
}

export function formatOpenApiSpecToMarkdown(
  parsed: unknown,
): { title?: string; description?: string; markdown: string } | null {
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
  const doc = callCoreWasmRaw<{ doc: { title?: string; description?: string; markdown: string } | null }>(
    'format_payload',
    {
      kind: 'openapi',
    },
    JSON.stringify(parsed),
  ).doc;
  if (!doc || !doc.markdown) return null;
  return {
    ...(doc.title ? { title: doc.title } : {}),
    ...(doc.description ? { description: doc.description } : {}),
    markdown: doc.markdown,
  };
}

const MAX_JSON_SCRAPE_JS_PARSE_CHARS = 2 * 1024 * 1024;
const LARGE_JSON_SNIFF_CHARS = 64 * 1024;

/**
 * Bounded sniff (no JS parse) for JSON too large to `JSON.parse` on the edge: reports an OpenAPI / Swagger spec
 * when a top-level-looking `"openapi"` / `"swagger"` key appears in the head, and a Jupyter notebook when
 * `"nbformat"` appears in the head or tail (notebooks serialize `cells` first and `nbformat` last) or the URL is
 * `.ipynb`. The Go formatters re-validate the full document, so a false positive just falls back to the preview.
 */
export function sniffLargeStructuredJsonKind(trimmed: string, finalUrl: string): 'openapi' | 'ipynb' | null {
  if (!trimmed.startsWith('{')) return null;
  const head = trimmed.slice(0, LARGE_JSON_SNIFF_CHARS);
  if (/^\{\s*"(?:openapi|swagger)"\s*:\s*"/.test(head) || /[{,]\s*"(?:openapi|swagger)"\s*:\s*"\d/.test(head)) {
    return 'openapi';
  }
  const tail = trimmed.length > LARGE_JSON_SNIFF_CHARS ? trimmed.slice(-LARGE_JSON_SNIFF_CHARS) : '';
  const nbKey = /[{,]\s*"nbformat"\s*:\s*\d/;
  if (nbKey.test(head) || nbKey.test(tail) || (/\.ipynb(?:$|[?#])/i.test(finalUrl) && /"cells"\s*:\s*\[/.test(head))) {
    return 'ipynb';
  }
  return null;
}

export function tryParseJsonPayloadForScrape(
  rawBody: string,
  contentType: unknown,
  finalUrl: string,
): {
  parsed: unknown;
  markdown: string;
  title?: string;
  description?: string;
  /** Set when a > 2 MiB OpenAPI spec / notebook was formatted by its dedicated Go formatter without a JS parse. */
  structuredKind?: 'openapi' | 'ipynb';
} | null {
  const ctLower = typeof contentType === 'string' ? contentType.toLowerCase() : '';
  const looksJsonCt = ctLower.includes('json');
  const looksJsonUrl = /\.(?:json|ipynb)(?:$|[?#])/i.test(finalUrl);
  const trimmed = rawBody.replace(/^\ufeff/, '').trim();
  if ((!looksJsonCt && !looksJsonUrl) || (!trimmed.startsWith('{') && !trimmed.startsWith('['))) {
    return null;
  }
  let parsed: unknown = null;
  if (trimmed.length <= MAX_JSON_SCRAPE_JS_PARSE_CHARS) {
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return null;
    }
  } else {
    // Too large for a JS parse: hand OpenAPI specs / notebooks straight to their Go formatters (raw input, within
    // the 4 MiB WASM input budget enforced upstream) instead of degrading them to the generic JSON preview.
    const kind = sniffLargeStructuredJsonKind(trimmed, finalUrl);
    if (kind) {
      try {
        const structured = callCoreWasmRaw<{ doc: { title?: string; description?: string; markdown: string } | null }>(
          'format_payload',
          { kind, url: finalUrl },
          trimmed,
        ).doc;
        if (structured?.markdown) {
          const title = structured.title;
          const md =
            kind === 'ipynb' && title && !structured.markdown.startsWith('# ')
              ? `# ${title}\n\n${structured.markdown}`
              : structured.markdown;
          return {
            parsed: null,
            markdown: md,
            structuredKind: kind,
            ...(title ? { title } : {}),
            ...(structured.description ? { description: structured.description } : {}),
          };
        }
      } catch {
        // Fall through to the generic bounded JSON preview below.
      }
    }
  }
  const doc = callCoreWasmRaw<{ doc: { title?: string; description?: string; markdown: string } | null }>(
    'format_payload',
    {
      kind: 'json_scrape',
      url: finalUrl,
    },
    trimmed,
  ).doc;
  if (!doc || !doc.markdown) return null;
  return {
    parsed,
    markdown: doc.markdown,
    ...(doc.title ? { title: doc.title } : {}),
    ...(doc.description ? { description: doc.description } : {}),
  };
}
