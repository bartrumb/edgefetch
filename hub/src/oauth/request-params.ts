/** Parsing of the `scope` and `resource` parameters. */
import { MCP_SCOPES, type McpScope, SUPPORTED_MCP_SCOPES } from './types';

export function parseRequestedScopes(
  rawScope: string | null | undefined,
): { ok: true; scopes: McpScope[] } | { ok: false; invalid: string[] } {
  if (!rawScope || !rawScope.trim()) return { ok: true, scopes: [...MCP_SCOPES] };
  const tokens = rawScope
    .split(/\s+/)
    .map((s) => s.trim())
    .filter((s) => Boolean(s) && s !== 'offline_access');
  if (tokens.length === 0) return { ok: true, scopes: [...MCP_SCOPES] };
  const invalid = tokens.filter((s) => !(SUPPORTED_MCP_SCOPES as readonly string[]).includes(s));
  if (invalid.length > 0) {
    return { ok: false, invalid };
  }
  return { ok: true, scopes: [...new Set(tokens as McpScope[])] };
}

export function normalizeResource(rawResource: string | null | undefined, origin: string): { ok: true; resource: string } | { ok: false } {
  const canonical = `${origin}/mcp`;
  if (!rawResource || !rawResource.trim()) return { ok: true, resource: canonical };
  try {
    const u = new URL(rawResource.trim());
    if (u.origin.toLowerCase() !== origin.toLowerCase()) return { ok: false };
    if (u.pathname === '/' || u.pathname === '' || u.pathname === '/mcp') {
      return { ok: true, resource: canonical };
    }
    return { ok: false };
  } catch {
    return { ok: false };
  }
}
