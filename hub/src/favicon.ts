import { APPLE_TOUCH_ICON_PNG_BASE64, FAVICON_PNG_BASE64 } from './favicon-assets';

/**
 * Unauthenticated raven icon routes (`/favicon.ico`, `/favicon.png`, `/apple-touch-icon.png`), mirroring the Go
 * hub's internal/hub/favicon.go. `/favicon.ico` carries PNG bytes, which every current browser accepts.
 */
const FAVICON_CACHE_CONTROL = 'public, max-age=86400';

/** Same-origin icon `<link>` tags for every hub HTML page (allowed by those pages' `default-src 'self'` CSP). */
export const ICON_LINK_TAGS =
  '<link rel="icon" type="image/png" href="/favicon.png">\n  <link rel="apple-touch-icon" href="/apple-touch-icon.png">';

/** Absolute `/favicon.png` URL plus metadata, for the MCP Implementation object's `icons` (MCP 2025-11-25+). */
export function mcpServerIcons(origin: string): Array<{ src: string; mimeType: string; sizes: string[] }> {
  return [{ src: `${origin.replace(/\/+$/, '')}/favicon.png`, mimeType: 'image/png', sizes: ['32x32'] }];
}

const decoded = new Map<string, Uint8Array<ArrayBuffer>>();
function pngBytes(b64: string): Uint8Array<ArrayBuffer> {
  let bytes = decoded.get(b64);
  if (!bytes) {
    const bin = atob(b64);
    bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    decoded.set(b64, bytes);
  }
  return bytes;
}

export function handleFaviconRoute(request: Request, url: URL): Response | null {
  if (request.method !== 'GET' && request.method !== 'HEAD') return null;
  let b64: string;
  switch (url.pathname) {
    case '/favicon.ico':
    case '/favicon.png':
      b64 = FAVICON_PNG_BASE64;
      break;
    case '/apple-touch-icon.png':
      b64 = APPLE_TOUCH_ICON_PNG_BASE64;
      break;
    default:
      return null;
  }
  const bytes = pngBytes(b64);
  return new Response(request.method === 'HEAD' ? null : bytes, {
    status: 200,
    headers: {
      'content-type': 'image/png',
      'content-length': String(bytes.byteLength),
      'cache-control': FAVICON_CACHE_CONTROL,
      'x-content-type-options': 'nosniff',
    },
  });
}
