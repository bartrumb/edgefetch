/** Which browser origins may call the hub, and the CORS headers they get. */
import { isLoopbackHost } from './redirects';

export const DEFAULT_TRUSTED_MCP_HOSTS = [
  'claude.ai',
  'claude.com',
  'antigravity.google',
  'chatgpt.com',
  'openai.com',
  'platform.openai.com',
  'cursor.sh',
  'cursor.com',
  'vscode.dev',
  'insiders.vscode.dev',
  'windsurf.com',
  'codeium.com',
  'modelcontextprotocol.io',
  'smithery.ai',
] as const;

export function isTrustedMcpBrowserOrigin(
  originHeader: string | null,
  selfOrigin: string,
  extraAllowedHosts: readonly string[] = [],
): boolean {
  if (!originHeader) return true;
  try {
    const u = new URL(originHeader);
    if (u.protocol === 'vscode-webview:') return true;
    const host = u.hostname.toLowerCase().replace(/\.+$/, '');
    if (isLoopbackHost(host)) {
      return u.protocol === 'http:' || u.protocol === 'https:';
    }
    if (u.protocol !== 'https:') return false;
    const selfHost = new URL(selfOrigin).hostname.toLowerCase().replace(/\.+$/, '');
    if (host === selfHost) return true;
    const allowlist = [...DEFAULT_TRUSTED_MCP_HOSTS, ...extraAllowedHosts];
    return allowlist.some((rawAllowed) => {
      const allowed = rawAllowed.trim().toLowerCase().replace(/^\*\./, '').replace(/^\.+|\.+$/g, '');
      return Boolean(allowed) && (host === allowed || host.endsWith(`.${allowed}`));
    });
  } catch {
    return false;
  }
}

export function oauthCorsHeaders(
  request: Request,
  selfOrigin: string,
  extraAllowedHosts: readonly string[] = [],
): Record<string, string> {
  const reqOrigin = request.headers.get('origin');
  if (!reqOrigin || !isTrustedMcpBrowserOrigin(reqOrigin, selfOrigin, extraAllowedHosts)) return {};
  try {
    const u = new URL(reqOrigin);
    const allowOrigin = u.protocol === 'vscode-webview:' ? reqOrigin : u.origin;
    return {
      'access-control-allow-origin': allowOrigin,
      'access-control-allow-methods': 'GET, POST, OPTIONS',
      'access-control-allow-headers': 'authorization, x-api-key, content-type, accept, mcp-protocol-version',
      vary: 'Origin',
    };
  } catch {
    return {};
  }
}
