import { classifyClosedApiMcpTarget, isInternalOnlyDealerPortalTarget } from '../mcp-catalog';
import { testAndListRemoteMcpTools } from '../mcp-federation';
import { isCommunityMcpBlocked, isSafePublicHttpsUrl, validateConnectorDomains } from '../mcp-registry';
import {
  buildMaskedAuthSummary,
  isValidMcpConnectorSlug,
  normalizeMcpConnectorSlug,
  sanitizeSecretHeadersInput,
  sealVaultCredentials,
  type StoredMcpServerRow,
  toPublicMcpServerSummary,
  type VaultSecretPayload,
} from '../mcp-vault';
import { readBodyTextCapped } from '../safe-input';
import { stripInvisibleSmugglingChars } from '../scrape-advanced';
import type { AdminSessionContext } from './context';
import { adminJson, withAdminAuditSpan } from './http';

/** `POST /admin/api/mcp/connect`: validates, seals and stores a connector for the signed-in user. */
export async function handleConnectorConnect(c: AdminSessionContext): Promise<Response | null> {
  const { path, deps, request, selfHost, userId, safeFetch } = c;

  if (path === '/admin/api/mcp/connect') {
    return withAdminAuditSpan('mcp_connect', async () => {
      if (!deps.vaultStore) return adminJson({ ok: false, error: 'vault_not_configured' }, 503);
      const capped = await readBodyTextCapped(request, 65_536);
      if (!capped.ok) return adminJson({ ok: false, error: 'payload_too_large' }, capped.error === 'too_large' ? 413 : 400);
      let body: Record<string, unknown> = {};
      try {
        const parsed = JSON.parse(capped.text || '{}') as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return adminJson({ ok: false, error: 'bad_json' }, 400);
        }
        body = parsed as Record<string, unknown>;
      } catch {
        return adminJson({ ok: false, error: 'invalid_json' }, 400);
      }

      const urlCheck = isSafePublicHttpsUrl(body.remoteUrl, selfHost);
      if (!urlCheck.ok) {
        return adminJson({ ok: false, error: 'invalid_remote_url', message: urlCheck.reason }, 400);
      }
      const closedConnect = classifyClosedApiMcpTarget({
        slug: body.slug,
        name: body.name,
        remoteUrl: urlCheck.normalized,
        remoteOrigin: urlCheck.origin,
      });
      if (closedConnect.refused) {
        return adminJson(
          { ok: false, status: 'closed_api_refusal', error: closedConnect.error, target: closedConnect.target, guidance: closedConnect.guidance, message: closedConnect.guidance },
          closedConnect.status,
        );
      }
      if (
        isInternalOnlyDealerPortalTarget({
          slug: body.slug,
          name: body.name,
          remoteUrl: urlCheck.normalized,
          remoteOrigin: urlCheck.origin,
        })
      ) {
        return adminJson(
          { ok: false, error: 'internal_dealer_portal_forbidden', message: 'Internal dealer portal connectors are not exposed on public MCP endpoints.' },
          403,
        );
      }
      if (
        isCommunityMcpBlocked({
          slug: typeof body.slug === 'string' ? body.slug.trim() : undefined,
          name: typeof body.name === 'string' ? body.name.trim() : undefined,
          remoteUrl: urlCheck.normalized,
          remoteOrigin: urlCheck.origin,
          trustTier: body.trustTier,
          untrusted: body.untrusted,
          source: body.source,
        })
      ) {
        return adminJson(
          {
            ok: false,
            error: 'community_mcp_vault_blocked',
            message: 'Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.',
          },
          403,
        );
      }
      const hdrCheck = sanitizeSecretHeadersInput({ bearerToken: body.bearerToken, headers: body.headers });
      if (!hdrCheck.ok) {
        return adminJson({ ok: false, error: 'invalid_headers', message: hdrCheck.error }, 400);
      }

      const autoRouteScrape = body.autoRouteScrape === true || body.routeScrapeDomains === true;
      const rawDomains = Array.isArray(body.domains)
        ? body.domains.filter((d): d is string => typeof d === 'string')
        : undefined;
      const domValidation = validateConnectorDomains(rawDomains, urlCheck.origin, autoRouteScrape);
      if (!domValidation.ok) {
        return adminJson({ ok: false, error: 'invalid_domains', message: domValidation.error }, 400);
      }
      const domains = domValidation.domains;

      const hasSecrets = Object.keys(hdrCheck.headers).length > 0;
      const authType = hasSecrets ? ('headers' as const) : ('none' as const);
      const secretPayload: VaultSecretPayload = hasSecrets
        ? { kind: 'headers', pinnedOrigin: urlCheck.origin, pinnedUrl: urlCheck.normalized, headers: hdrCheck.headers }
        : { kind: 'none', pinnedOrigin: urlCheck.origin, pinnedUrl: urlCheck.normalized };

      const cleanName =
        stripInvisibleSmugglingChars(typeof body.name === 'string' ? body.name : '').trim().slice(0, 120) ||
        urlCheck.url.hostname;
      if (body.slug !== undefined && typeof body.slug !== 'string') {
        return adminJson({ ok: false, error: 'invalid_slug', message: 'Connector slug must be a string.' }, 400);
      }
      const rawExplicitSlug = typeof body.slug === 'string' ? body.slug.trim() : '';
      if (rawExplicitSlug.length > 0 && !isValidMcpConnectorSlug(rawExplicitSlug.toLowerCase())) {
        return adminJson(
          {
            ok: false,
            error: 'invalid_slug',
            message: 'Connector slug must match /^[a-z0-9][a-z0-9_-]{0,47}$/ and must not contain "__".',
          },
          400,
        );
      }
      const slug = rawExplicitSlug.length > 0 ? rawExplicitSlug.toLowerCase() : normalizeMcpConnectorSlug(cleanName);
      if (!isValidMcpConnectorSlug(slug)) {
        return adminJson({ ok: false, error: 'invalid_slug', message: 'Invalid connector slug.' }, 400);
      }

      const now = Date.now();
      const existing = await deps.vaultStore.getServer(userId, slug);
      const serverId = existing?.id ?? `mcp_${crypto.randomUUID().replace(/-/g, '').slice(0, 20)}`;

      let encryptedCredentials: string | null = null;
      let secretVersion = 2;
      if (hasSecrets) {
        const sealed = await sealVaultCredentials({
          vaultMasterKey: deps.vaultMasterKey,
          userId,
          id: serverId,
          slug,
          authType,
          remoteOrigin: urlCheck.origin,
          payload: secretPayload,
        });
        if (!sealed.ok) {
          return adminJson(sealed, sealed.status);
        }
        encryptedCredentials = sealed.ciphertext;
        secretVersion = sealed.secretVersion;
      }

      let cachedTools = existing?.cachedTools ?? [];
      let lastVerifiedAt = existing?.lastVerifiedAt ?? null;
      let lastError: string | null = null;

      if (body.skipVerify !== true) {
        const tested = await testAndListRemoteMcpTools({
          remoteUrl: urlCheck.normalized,
          transport: body.transport === 'sse' ? 'sse' : 'streamable-http',
          secret: secretPayload,
          fetchFn: safeFetch,
          selfHost,
        });
        if (tested.ok) {
          cachedTools = tested.tools;
          lastVerifiedAt = now;
        } else {
          lastError = tested.message.slice(0, 240);
          if (body.requireVerify === true) {
            return adminJson({ ok: false, error: tested.error, message: tested.message }, tested.status);
          }
        }
      }

      const row: StoredMcpServerRow = {
        id: serverId,
        userId,
        slug,
        name: cleanName,
        remoteUrl: urlCheck.normalized,
        remoteOrigin: urlCheck.origin,
        transport: body.transport === 'sse' ? 'sse' : 'streamable-http',
        authType,
        secretVersion,
        encryptedCredentials,
        authSummary: buildMaskedAuthSummary(secretPayload),
        domains,
        autoRouteScrape,
        cachedTools,
        toolCount: cachedTools.length,
        enabled: body.enabled !== false,
        lastVerifiedAt,
        lastError,
        createdAt: existing?.createdAt ?? now,
        updatedAt: now,
      };

      await deps.vaultStore.upsertServer(row);
      return adminJson({ ok: true, server: toPublicMcpServerSummary(row) }, 200);
    });
  }

  return null;
}
