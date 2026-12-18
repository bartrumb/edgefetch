/** Keeps secrets, query strings and sign-in data out of traces. */
export type SpanAttributes = Record<string, string | number | boolean | undefined>;

const SENSITIVE_ATTR_KEY_RE =
  /(?:token|secret|password|authorization|cookie|api[_.-]?key|web[_.-]?key|registration[_.-]?key|subscription[_.-]?key|passkey|auth[_.-]?key|credential|private[_.-]?key|bearer|csrf|sealed|verifier|session[_.-]?id)/i;
const SENSITIVE_CASE_SENSITIVE_ATTR_KEY_RE = /(?:^|[._-])UserID$/;
const URL_ATTR_KEY_RE = /^(?:url\.full|http\.url|url|target\.url|origin\.url)$/i;
// `token=…`, `"api_key": "…"` and the like, also with an encoded equals sign.
const SECRET_VALUE_RE =
  /(\b[a-z0-9_.-]{0,32}(?:api[_.-]?key|web[_.-]?key|registration[_.-]?key|authorization[_.-]?key|subscription[_.-]?key|passkey|auth[_.-]?key|access[_.-]?token|refresh[_.-]?token|client[_.-]?secret|token|secret|password|passwd|pwd|signature|sig|code)["']?[ \t]*(?:[:=]|%3[Dd])[ \t]*["']?)([^\s&"'`,;)\]}]+)/gi;
const USER_ID_VALUE_RE = /(\bUserID["']?[ \t]*(?:[:=]|%3[Dd])[ \t]*["']?)([^\s&"'`,;)\]}]+)/g;

const redactSecretValues = (text: string) => text.replace(SECRET_VALUE_RE, '$1[redacted]').replace(USER_ID_VALUE_RE, '$1[redacted]');

function scrubFreeTextUrlsAndSecrets(raw: string): string {
  const bounded = raw.length > 4096 ? raw.slice(0, 4096) : raw;
  const withScrubbedUrls = bounded.replace(
    /(?:blob:)?(?:https?|wss?|ftps?):(?:\/\/|\\\/\\\/)[^\s"'<>)\]}]+/gi,
    (match) => {
      const hadEscapedSlashes = match.includes('\\/');
      const unescaped = hadEscapedSlashes ? match.replace(/\\\//g, '/') : match;
      const cleaned = sanitizeUrlForSpan(unescaped);
      return hadEscapedSlashes ? cleaned.replace(/\//g, '\\/') : cleaned;
    },
  );
  const withScrubbedSchemeless = withScrubbedUrls.replace(
    /(^|[\s"'([{,;])([A-Za-z0-9_.+-]{1,64}):([^\s/@"'<>()[\]{};,\\]{1,256})@(\[[0-9a-fA-F:]+\]|[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+|localhost)(?::\d{1,5})?/g,
    (_m, pre: string, _user: string, _pass: string, host: string) => `${pre}[redacted]@${host}`,
  );
  const withoutTokens = withScrubbedSchemeless
    .replace(/\bBearer(?:[ \t]+|[ \t]*:[ \t]*)\S+/gi, 'Bearer [redacted]')
    .replace(/\bBasic(?:[ \t]+|[ \t]*:[ \t]*)\S+/gi, 'Basic [redacted]')
    .replace(/\b(?:efc|efa|efr)_[A-Za-z0-9_-]{8,}\b/g, '[redacted]');
  return redactSecretValues(withoutTokens);
}

/** Strips URL query strings, fragments, userinfo, and inline secrets from span error messages. */
export function sanitizeErrorMessageForSpan(errOrMsg: unknown, fallback = ''): string {
  const message = String((errOrMsg instanceof Error ? errOrMsg.message : errOrMsg) ?? '').trim();
  return scrubFreeTextUrlsAndSecrets(message || fallback).slice(0, 256);
}

/** Strips query strings, fragments, and embedded credentials from URLs before attaching to spans. */
export function sanitizeUrlForSpan(rawUrl: string): string {
  const trimmed = rawUrl.trim().replace(/\\\//g, '/');
  if (!trimmed) return '';
  if (trimmed.toLowerCase().startsWith('blob:')) {
    const inner = sanitizeUrlForSpan(trimmed.slice(5));
    return (inner ? `blob:${inner}` : 'blob:').slice(0, 512);
  }
  try {
    const u = new URL(trimmed);
    if (u.protocol && u.host) {
      return `${u.protocol}//${u.host}${u.pathname}`.slice(0, 512);
    }
  } catch {
    // Fallback for malformed URLs below
  }
  return redactSecretValues(trimmed.replace(/:\/\/[^/?#\s]+@/g, '://').replace(/[?#].*$/, '')).slice(0, 512);
}

/** Sanitizes span attributes by redacting secret keys/values and stripping URL query/userinfo. */
export function sanitizeSpanAttributes(attrs?: SpanAttributes): Record<string, string | number | boolean> {
  const out: Record<string, string | number | boolean> = {};
  if (!attrs) return out;
  for (const [key, value] of Object.entries(attrs)) {
    if (value === undefined) continue;
    if (typeof value === 'string') {
      if (SENSITIVE_ATTR_KEY_RE.test(key) || SENSITIVE_CASE_SENSITIVE_ATTR_KEY_RE.test(key)) {
        out[key] = '[redacted]';
      } else if (URL_ATTR_KEY_RE.test(key)) {
        out[key] = sanitizeUrlForSpan(value).slice(0, 512);
      } else {
        out[key] = scrubFreeTextUrlsAndSecrets(value).slice(0, 512);
      }
    } else if (typeof value === 'number') {
      if (Number.isFinite(value)) out[key] = value;
    } else if (typeof value === 'boolean') {
      out[key] = value;
    }
  }
  return out;
}
