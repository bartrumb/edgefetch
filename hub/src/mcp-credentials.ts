/** Signs in to a connected MCP server with the credentials its owner stored, and renews OAuth tokens that ran out. */
import { askForTokens, type IssuedSecret, type TokenRequest } from './mcp-oauth';
import type { RemoteMcpExchange, RemoteMcpFailure } from './mcp-remote';
import {
  sealVaultCredentials,
  unsealVaultCredentials,
  type McpVaultStore,
  type StoredMcpServerRow,
  type VaultSecretPayload,
} from './mcp-vault';
import { withOptionalSpan, type RequestTracer } from './otel';
import { callCoreWasm } from './wasm-bridge';

export interface CredentialExchange {
  secret: VaultSecretPayload | null;
  fetchFn: typeof fetch;
  selfHost?: string;
  tracer?: RequestTracer | null;
  deadlineAt: number;
}

export interface CredentialStore {
  vaultStore: McpVaultStore;
  vaultMasterKey: string | undefined;
  now: number;
}

type OAuthSecret = NonNullable<VaultSecretPayload['oauth']>;
type Renewal =
  | { ok: true; secret: VaultSecretPayload }
  | { ok: false; error: string; hardFailure?: Omit<RemoteMcpFailure, 'ok'> };

interface RenewalPlan {
  due: boolean;
  request?: TokenRequest;
  timeoutMs?: number;
  problem?: string;
  hardFailure?: Omit<RemoteMcpFailure, 'ok'>;
}

interface SecretGate {
  ok: boolean;
  status?: number;
  error?: string;
  message?: string;
  secret?: VaultSecretPayload;
  needsUnseal?: boolean;
  secretVersion?: number;
}

/** Opens a server's credentials. Also moves them to the current encryption when they were stored with an older one. */
export async function unsealServerSecret(
  server: StoredMcpServerRow,
  store: CredentialStore,
): Promise<{ ok: true; secret: VaultSecretPayload } | RemoteMcpFailure> {
  const gate = callCoreWasm<SecretGate>('mcp_server_secret_gate', { row: server });
  if (!gate.ok) return { ok: false, status: gate.status ?? 403, error: gate.error ?? '', message: gate.message ?? '' };
  if (!gate.needsUnseal && gate.secret) return { ok: true, secret: gate.secret };
  const { id, userId, encryptedCredentials } = server;
  const unsealed = await unsealVaultCredentials({
    vaultMasterKey: store.vaultMasterKey,
    userId,
    remoteOrigin: server.remoteOrigin,
    remoteUrl: server.remoteUrl,
    id,
    slug: server.slug,
    authType: server.authType,
    secretVersion: gate.secretVersion ?? 1,
    ciphertext: encryptedCredentials!,
  });
  if (!unsealed.ok) return unsealed;
  if (unsealed.resealed) {
    const { ciphertext, secretVersion } = unsealed.resealed;
    const next = { encryptedCredentials: ciphertext, secretVersion, updatedAt: store.now };
    const stored = await store.vaultStore.resealServerSecret({
      id,
      userId,
      expectedEncryptedCredentials: encryptedCredentials!,
      ...next,
    });
    if (stored) Object.assign(server, next);
  }
  return { ok: true, secret: unsealed.payload };
}

async function runPlannedRenewal(
  server: StoredMcpServerRow,
  oauth: OAuthSecret,
  plan: RenewalPlan,
  x: CredentialExchange,
  store: CredentialStore,
  forced: boolean,
): Promise<Renewal> {
  if (plan.problem || !plan.request) {
    return { ok: false, error: plan.problem ?? '', ...(plan.hardFailure ? { hardFailure: plan.hardFailure } : {}) };
  }
  const { remoteUrl, remoteOrigin } = server;
  const answer = await askForTokens(plan.request, x.fetchFn, plan.timeoutMs).catch((err: unknown) => ({
    status: 0,
    body: err instanceof Error ? err.message : '',
  }));
  const issued = callCoreWasm<IssuedSecret & { problem: string; failure?: Omit<RemoteMcpFailure, 'ok'> | null }>(
    'mcp_oauth_renewed',
    { ...answer, oauth, remoteUrl, remoteOrigin, nowMs: store.now, forced },
  );
  if (issued.problem) {
    return { ok: false, error: issued.problem, ...(issued.failure ? { hardFailure: issued.failure } : {}) };
  }
  const { secret, authSummary } = issued;

  const sealed = await sealVaultCredentials({
    vaultMasterKey: store.vaultMasterKey,
    userId: server.userId,
    remoteOrigin: server.remoteOrigin,
    id: server.id,
    slug: server.slug,
    authType: server.authType,
    payload: secret,
  });
  if (!sealed.ok) {
    return {
      ok: false,
      error: sealed.error,
      hardFailure: { status: sealed.status, error: sealed.error, message: sealed.message },
    };
  }
  const expected = server.encryptedCredentials;
  if (expected) {
    const swapped = await store.vaultStore.resealServerSecret({
      id: server.id,
      userId: server.userId,
      expectedEncryptedCredentials: expected,
      encryptedCredentials: sealed.ciphertext,
      secretVersion: sealed.secretVersion,
      updatedAt: store.now,
    });
    if (swapped) {
      server.encryptedCredentials = sealed.ciphertext;
      server.secretVersion = sealed.secretVersion;
      server.authSummary = authSummary;
      server.updatedAt = store.now;
    }
  } else {
    const latest = await store.vaultStore.getServer(server.userId, server.id);
    if (latest) {
      await store.vaultStore.upsertServer({
        ...latest,
        encryptedCredentials: sealed.ciphertext,
        secretVersion: sealed.secretVersion,
        authSummary,
        updatedAt: store.now,
      });
      server.encryptedCredentials = sealed.ciphertext;
      server.secretVersion = sealed.secretVersion;
      server.authSummary = authSummary;
      server.updatedAt = store.now;
    }
  }
  return { ok: true, secret };
}

/**
 * Runs a request with the server's credentials in `x.secret`. An OAuth token is renewed before the request when it is
 * about to run out, and once more when the server refuses it.
 */
export async function withServerCredentials<T extends { ok: true }>(
  server: StoredMcpServerRow,
  x: CredentialExchange,
  store: CredentialStore,
  run: (tokenRefreshed: boolean) => Promise<T | RemoteMcpFailure>,
): Promise<T | RemoteMcpFailure> {
  const unsealed = await unsealServerSecret(server, store);
  if (!unsealed.ok) return unsealed;
  x.secret = unsealed.secret;

  const planAndRenew = async (forced: boolean): Promise<{ ran: boolean; renewed?: Renewal }> => {
    const oauth = x.secret?.kind === 'oauth2' ? x.secret.oauth : undefined;
    if (!oauth) return { ran: false };
    const plan = callCoreWasm<RenewalPlan>('mcp_oauth_renewal', {
      oauth,
      remoteOrigin: server.remoteOrigin,
      selfHost: x.selfHost ?? '',
      nowMs: store.now,
      deadlineAt: x.deadlineAt,
      wallNowMs: Date.now(),
      forced,
    });
    if (!plan.due) return { ran: false };
    const renewed = await withOptionalSpan(
      x.tracer,
      'edgefetch.mcp.oauth_refresh',
      { 'mcp.server': server.slug, 'mcp.force_refresh': forced, 'url.full': server.remoteOrigin },
      () => runPlannedRenewal(server, oauth, plan, x, store, forced),
      (result) => ({ 'mcp.oauth_refreshed': result.ok, 'mcp.error': !result.ok }),
    );
    if (renewed.ok) x.secret = renewed.secret;
    return { ran: true, renewed };
  };

  let refreshed = false;
  const proactive = await planAndRenew(false);
  if (proactive.ran && proactive.renewed) {
    if (!proactive.renewed.ok && proactive.renewed.hardFailure) {
      return { ok: false, ...proactive.renewed.hardFailure };
    }
    refreshed = proactive.renewed.ok;
  }
  const result = await run(refreshed);
  if (result.ok || !result.isUnauthorized) return result;
  const retry = await planAndRenew(true);
  return retry.ran && retry.renewed?.ok ? run(true) : result;
}
