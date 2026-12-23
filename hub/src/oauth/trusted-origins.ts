/** Which browser origins may call the hub, and the CORS headers they get. */
import { askOnce } from './rules';

function checkBrowserOrigin(
  origin: string,
  self: string,
  allowed: readonly string[],
): { trusted: boolean; oauthCors: Record<string, string> } {
  return askOnce<{ trusted: boolean; oauthCors: Record<string, string> }>('trusted_browser_origin', {
    origin,
    self,
    allowed,
  });
}

export function isTrustedMcpBrowserOrigin(origin: string | null, self: string, allowed: readonly string[] = []): boolean {
  // Programs send no Origin.
  return !origin || checkBrowserOrigin(origin, self, allowed).trusted;
}

export function oauthCorsHeaders(request: Request, self: string, allowed: readonly string[] = []): Record<string, string> {
  const origin = request.headers.get('origin');
  if (!origin) return {};
  const { trusted, oauthCors } = checkBrowserOrigin(origin, self, allowed);
  return trusted ? { ...oauthCors } : {};
}
