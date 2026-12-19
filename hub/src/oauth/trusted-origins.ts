/** Which browser origins may call the hub, and the CORS headers they get. */
import { askOnce } from './rules';

export function isTrustedMcpBrowserOrigin(origin: string | null, self: string, allowed: readonly string[] = []): boolean {
  // Programs send no Origin.
  return !origin || askOnce<{ trusted: boolean }>('trusted_browser_origin', { origin, self, allowed }).trusted;
}

export function oauthCorsHeaders(request: Request, self: string, allowed: readonly string[] = []): Record<string, string> {
  const origin = request.headers.get('origin');
  if (!origin || !isTrustedMcpBrowserOrigin(origin, self, allowed)) return {};
  return {
    'access-control-allow-origin': origin.startsWith('vscode-webview:') ? origin : new URL(origin).origin,
    'access-control-allow-methods': 'GET, POST, OPTIONS',
    'access-control-allow-headers': 'authorization, x-api-key, content-type, accept, mcp-protocol-version',
    vary: 'Origin',
  };
}
