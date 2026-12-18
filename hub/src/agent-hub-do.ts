/**
 * `AgentHubDO`: the Durable Object that holds the nodes' hibernating WebSockets and the hub's SQLite state. Fetch
 * dispatch is in `AgentHubEngine`; the RPC methods below hand each call to the store that owns the data.
 */
import { DurableObject } from 'cloudflare:workers';
import {
  ACCESS_POLICY_SQLITE_SCHEMA,
  type AccessPolicyRuleRow,
  type AccessPolicyStore,
  createSqliteAccessPolicyStore,
  type McpServerShareRow,
} from './access-policy';
import {
  ACTIVITY_SQLITE_SCHEMA,
  type ActivityStore,
  createSqliteActivityStore,
  type HubEventInput,
  type HubEventRecord,
  type McpClientActivity,
  type McpTurnRecordInput,
  sanitizeDetails,
} from './activity-log';
import {
  type AffinityPin,
  type AgentAttachment,
  type AgentDispatchResult,
  AgentHubEngine,
  type ArtifactDispatchPolicy,
  type AuthorizeArtifactUploadParams,
  type AuthorizeArtifactUploadResult,
  type CompleteJobResult,
  type HostHealthRecord,
  type HubSocketLike,
  type NodeRelayResult,
} from './agent-hub';
import {
  AGENT_HUB_SQLITE_SCHEMA,
  createSqliteAffinityStore,
  createSqliteCooldownStore,
  createSqliteHostHealthStore,
  createSqliteHostWindowStore,
  createSqliteSiteStatsStore,
} from './agent-hub-stores';
import {
  API_KEYS_VAULT_SQLITE_SCHEMA,
  type ApiKeyVaultStore,
  createSqliteApiKeyVaultStore,
  type PublicUserApiKeySummary,
  type StoredUserApiKeyRow,
} from './api-keys';
import type {
  CallerKeyEvent,
  CallerKeyResolution,
  CallerKeyRow,
  CallerKeySummary,
  LegacyCallerTokenUsage,
  LegacyCallerTokenUseBatch,
  ResolveCallerKeyParams,
} from './caller-keys';
import { createSqliteHubSettingsStore, HUB_SETTINGS_SQLITE_SCHEMA, type HubSettingsStore } from './dev-telemetry';
import type { Env } from './env';
import {
  createSqliteHubSecretsStore,
  HUB_SECRETS_SQLITE_SCHEMA,
  type HubSecretRow,
  type HubSecretsStore,
} from './hub-secrets';
import {
  createSqliteMcpVaultStore,
  MCP_VAULT_SQLITE_SCHEMA,
  type McpVaultStore,
  type PendingMcpOAuthStateRow,
  type StoredMcpServerRow,
} from './mcp-vault';
import type { RelayOptions, RelayReplyBody, RelayRequestBody } from './node-relay';
import {
  createSqliteNodeTokenStore,
  type NodeTokenLookup,
  type NodeTokenRow,
  type NodeTokenStore,
  type NodeTokenSummary,
} from './node-tokens';
import {
  createSqliteOAuthStore,
  type HubUserRecord,
  OAUTH_SQLITE_SCHEMA,
  type OAuthClientRecord,
  type OAuthCodeRecord,
  type OAuthGrantSummary,
  type OAuthStore,
  type OAuthTokenRecord,
  type RotateRefreshParams,
  type RotateRefreshResult,
  type SqlStorageLike,
  type UserRole,
} from './oauth';
import {
  buildTrackerListWsFrames,
  isTrackerListDisabled,
  loadStoredTrackerList,
  refreshHubTrackerList,
  resolveExtraNeverBlockHosts,
} from './tracker-list';

const DAILY_CLEANUP_INTERVAL_MS = 24 * 60 * 60_000;

export class AgentHubDO extends DurableObject<Env> {
  private readonly engine: AgentHubEngine;
  private readonly oauth: OAuthStore;
  private readonly mcpVault: McpVaultStore;
  private readonly apiKeyVault: ApiKeyVaultStore;
  private readonly activity: ActivityStore;
  private readonly settings: HubSettingsStore;
  private readonly hubSecrets: HubSecretsStore;
  private readonly nodeTokens: NodeTokenStore;
  private readonly accessPolicy: AccessPolicyStore;
  private readonly helloLogBySocket = new WeakMap<WebSocket, number>();
  private alarmScheduled = false;
  private trackerHydrated = false;
  private trackerHydrateRetryAt = 0;

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    this.ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair('ping', 'pong'));
    this.ctx.blockConcurrencyWhile(async () => {
      this.ctx.storage.sql.exec(`
        ${AGENT_HUB_SQLITE_SCHEMA}
        ${OAUTH_SQLITE_SCHEMA}
        ${MCP_VAULT_SQLITE_SCHEMA}
        ${API_KEYS_VAULT_SQLITE_SCHEMA}
        ${ACTIVITY_SQLITE_SCHEMA}
        ${HUB_SETTINGS_SQLITE_SCHEMA}
        ${HUB_SECRETS_SQLITE_SCHEMA}
        ${ACCESS_POLICY_SQLITE_SCHEMA}
      `);
      const existingAlarm = await this.ctx.storage.getAlarm();
      if (existingAlarm === null) {
        await this.ctx.storage.setAlarm(Date.now() + DAILY_CLEANUP_INTERVAL_MS);
      }
      this.alarmScheduled = true;
    });

    let selfHost: string | undefined;
    if (env.EDGEFETCH_PUBLIC_ORIGIN) {
      try {
        selfHost = new URL(env.EDGEFETCH_PUBLIC_ORIGIN).hostname;
      } catch {
        // ignore invalid EDGEFETCH_PUBLIC_ORIGIN
      }
    }
    this.engine = new AgentHubEngine({
      getSockets: (tag) => this.ctx.getWebSockets(tag) as unknown as HubSocketLike[],
      cooldowns: createSqliteCooldownStore(this.ctx.storage.sql),
      hostWindows: createSqliteHostWindowStore(this.ctx.storage.sql),
      affinities: createSqliteAffinityStore(this.ctx.storage.sql),
      hostHealth: createSqliteHostHealthStore(this.ctx.storage.sql),
      siteStats: createSqliteSiteStatsStore(this.ctx.storage.sql),
      ...(selfHost ? { selfHost } : {}),
    });
    this.oauth = createSqliteOAuthStore(this.ctx.storage.sql as unknown as SqlStorageLike);
    this.mcpVault = createSqliteMcpVaultStore(this.ctx.storage.sql as unknown as SqlStorageLike);
    this.apiKeyVault = createSqliteApiKeyVaultStore(this.ctx.storage.sql as unknown as SqlStorageLike);
    this.activity = createSqliteActivityStore(this.ctx.storage.sql as unknown as SqlStorageLike);
    this.settings = createSqliteHubSettingsStore(this.ctx.storage.sql as unknown as SqlStorageLike);
    this.hubSecrets = createSqliteHubSecretsStore(this.ctx.storage.sql as unknown as SqlStorageLike);
    this.nodeTokens = createSqliteNodeTokenStore(this.ctx.storage.sql as unknown as SqlStorageLike);
    this.accessPolicy = createSqliteAccessPolicyStore(this.ctx.storage.sql as unknown as SqlStorageLike);
  }

  override async alarm(): Promise<void> {
    const now = Date.now();
    this.ctx.storage.sql.exec('DELETE FROM site_cooldowns WHERE expires_at <= ?', now);
    this.ctx.storage.sql.exec('DELETE FROM host_windows WHERE next_allowed_at <= ?', now);
    this.ctx.storage.sql.exec('DELETE FROM host_affinities WHERE expires_at <= ?', now);
    this.ctx.storage.sql.exec('DELETE FROM oauth_codes WHERE expires_at <= ?', now);
    this.ctx.storage.sql.exec('DELETE FROM oauth_tokens WHERE expires_at <= ?', now);
    this.ctx.storage.sql.exec('DELETE FROM mcp_oauth_states WHERE expires_at <= ?', now);
    this.ctx.storage.sql.exec('DELETE FROM auth_failures WHERE reset_at <= ?', now);
    this.ctx.storage.sql.exec('DELETE FROM admin_revocations WHERE expires_at <= ?', now);

    // Cold-R2 EasyPrivacy bootstrap: if R2 has no stored tracker list yet when a background DO alarm fires,
    // hydrate EasyPrivacy once (still strictly obeying the 6-hour MIN_TRACKER_POLL_INTERVAL_MS floor) and
    // broadcast immediately to connected browser-v1 agents without waiting up to 24h for 04:00 UTC cron.
    const trackerBucket = this.env.ARTIFACTS ?? this.env.TRACKER_BUCKET;
    if (trackerBucket && !isTrackerListDisabled(this.env)) {
      const settingVal = await this.settings.getSetting('tracker_list').catch(() => null);
      if (!isTrackerListDisabled(this.env, settingVal)) {
        const stored = await loadStoredTrackerList(trackerBucket);
        if (!stored) {
          const refreshed = await refreshHubTrackerList({
            bucket: trackerBucket,
            fetchFn: this.env.SAFE_PUBLIC_FETCH ?? this.env.SAFE_FETCH ?? fetch,
            env: this.env,
            hubSettingValue: settingVal,
            publicOrigin: this.env.EDGEFETCH_PUBLIC_ORIGIN,
          }).catch(() => null);
          if (refreshed?.current) {
            const extraAllow = resolveExtraNeverBlockHosts({ publicOrigin: this.env.EDGEFETCH_PUBLIC_ORIGIN });
            await this.syncTrackerList(
              refreshed.current.meta.version,
              buildTrackerListWsFrames(refreshed.current, extraAllow),
            );
            await Promise.resolve(
              this.activity.recordEvent({
                level: 'info',
                category: 'agent',
                event: 'tracker_list_refreshed',
                summary: `Bootstrapped EasyPrivacy tracker list v${refreshed.current.meta.version} (${refreshed.current.meta.hostCount} hosts) via DO alarm`,
                details: {
                  version: refreshed.current.meta.version,
                  hostCount: refreshed.current.meta.hostCount,
                  source: 'do_alarm_bootstrap',
                },
              }),
            ).catch(() => undefined);
          }
        }
      }
    }

    await this.ctx.storage.setAlarm(now + DAILY_CLEANUP_INTERVAL_MS);
    this.alarmScheduled = true;
  }

  private async ensureTrackerListHydrated(): Promise<void> {
    const now = Date.now();
    if (this.trackerHydrated || now < this.trackerHydrateRetryAt) return;
    const settingVal = await this.settings.getSetting('tracker_list').catch(() => null);
    if (isTrackerListDisabled(this.env, settingVal)) {
      this.trackerHydrated = true;
      return;
    }
    const bucket = this.env.ARTIFACTS ?? this.env.TRACKER_BUCKET;
    if (!bucket) {
      this.trackerHydrated = true;
      return;
    }
    const stored = await loadStoredTrackerList(bucket);
    if (!stored) {
      this.trackerHydrateRetryAt = now + 60_000;
      const nextAlarm = await this.ctx.storage.getAlarm().catch(() => null);
      if (!nextAlarm || nextAlarm > now + 60_000) {
        await this.ctx.storage.setAlarm(now + 10_000).catch(() => undefined);
      }
      return;
    }
    this.trackerHydrated = true;
    const extraAllow = resolveExtraNeverBlockHosts({ publicOrigin: this.env.EDGEFETCH_PUBLIC_ORIGIN });
    this.engine.setTrackerListBroadcast(stored.meta.version, buildTrackerListWsFrames(stored, extraAllow));
  }

  async syncTrackerList(version: string | null, frames: string[]): Promise<void> {
    this.trackerHydrated = true;
    this.trackerHydrateRetryAt = 0;
    this.engine.setTrackerListBroadcast(version, frames);
  }

  override async fetch(request: Request): Promise<Response> {
    if (request.headers.get('upgrade')?.toLowerCase() !== 'websocket') {
      return Response.json({ error: 'upgrade_required' }, { status: 426 });
    }
    await this.ensureTrackerListHydrated();
    const siteId = (request.headers.get('x-verified-site') ?? '').trim().toLowerCase();
    const arch = request.headers.get('x-agent-arch');
    const version = request.headers.get('x-agent-version');
    const browserVersion = request.headers.get('x-agent-browser-version');
    const browserSandbox = request.headers.get('x-agent-browser-sandbox');
    const capabilities = request.headers.get('x-agent-capabilities');
    const maxJobs = request.headers.get('x-agent-max-jobs');
    const publicIp = request.headers.get('x-verified-ip') ?? request.headers.get('cf-connecting-ip');

    const pair = new WebSocketPair();
    const [client, server] = Object.values(pair);
    this.ctx.acceptWebSocket(server, [`site:${siteId}`]);
    const att = this.engine.registerAgent(server as unknown as HubSocketLike, siteId, arch, {
      version,
      browserVersion,
      browserSandbox,
      publicIp,
      capabilities,
      maxJobs,
    });
    server.send(JSON.stringify({ type: 'hello', siteId: att.siteId }));
    this.engine.sendCurrentTrackerListToSocket(server as unknown as HubSocketLike);
    await this.activity.recordEvent({
      level: 'info',
      category: 'agent',
      event: 'agent_ws_connected',
      summary: `Remote node "${att.siteId}" (${att.version ? `v${att.version}, ` : ''}${att.arch}) connected over WebSocket`,
      details: sanitizeDetails({ siteId: att.siteId, arch: att.arch, version: att.version ?? null }),
    });
    const selectedProto = (request.headers.get('sec-websocket-protocol') ?? '')
      .split(',')
      .map((s) => s.trim())
      .find((s) => s === 'edgefetch-agent');
    return new Response(null, {
      status: 101,
      webSocket: client,
      ...(selectedProto ? { headers: { 'sec-websocket-protocol': selectedProto } } : {}),
    });
  }

  async listAgents(): Promise<{
    connected: number;
    distinctPublicIps: number;
    trackerListVersion: string | null;
    agents: AgentAttachment[];
  }> {
    await this.ensureTrackerListHydrated();
    return this.engine.listAgents();
  }

  async listAffinities(): Promise<AffinityPin[]> {
    return this.engine.listAffinities();
  }

  /** Node processing: forwards one hub API request to a connected node and returns its reply (null: no node). */
  async relayToNode(envelope: RelayRequestBody, opts?: RelayOptions): Promise<NodeRelayResult | null> {
    return await this.engine.relayToNode(envelope, opts);
  }

  async hasPendingRelay(jobId: string, nonce: string, siteId: string): Promise<boolean> {
    return this.engine.hasPendingRelay(jobId, nonce, siteId);
  }

  async takeRelaySearch(jobId: string, nonce: string, siteId: string): Promise<{ userId: string; isPrivate: boolean } | null> {
    return this.engine.takeRelaySearch(jobId, nonce, siteId);
  }

  async deliverRelayReply(jobId: string, nonce: string, siteId: string, reply: RelayReplyBody): Promise<boolean> {
    return this.engine.deliverRelayReply(jobId, nonce, siteId, reply);
  }

  async clearAffinities(siteId?: string): Promise<void> {
    this.engine.clearAffinities(siteId);
  }

  async listHostHealth(limit = 100): Promise<HostHealthRecord[]> {
    return this.engine.listHostHealth(limit);
  }

  async recordHostOutcome(params: {
    host: string;
    status: number;
    outcome: string;
    ttfbMs?: number;
    retryAfterMs?: number;
    wafVendor?: string;
  }): Promise<void> {
    this.engine.recordHostOutcome(params);
  }

  async recordHubEvents(events: HubEventInput[]): Promise<void> {
    for (const ev of events) {
      await this.activity.recordEvent(ev);
    }
  }

  async clearHubEvents(): Promise<void> {
    await this.activity.clearEvents();
  }

  async recordMcpCall(params: {
    principal: string;
    authType: 'oauth' | 'bearer_token';
    userAgent: string;
    method: string;
    now?: number;
  }): Promise<void> {
    await this.activity.recordMcpCall(params);
  }

  async recordMcpTurn(params: McpTurnRecordInput): Promise<void> {
    if (this.activity.recordMcpTurn) {
      await this.activity.recordMcpTurn(params);
      return;
    }
    await this.activity.recordMcpCall(params);
    if (params.event) {
      await this.activity.recordEvent(params.event);
    }
  }

  async getPortalState(now: number): Promise<{
    connected: number;
    distinctPublicIps: number;
    trackerListVersion: string | null;
    agents: AgentAttachment[];
    affinities: AffinityPin[];
    grants: OAuthGrantSummary[];
    mcpClients: McpClientActivity[];
    events: HubEventRecord[];
    users: HubUserRecord[];
  }> {
    await this.ensureTrackerListHydrated();
    const fleet = this.engine.listAgents();
    return {
      ...fleet,
      affinities: this.engine.listAffinities(),
      grants: await this.oauth.listGrants(now),
      mcpClients: await this.activity.listMcpClients(),
      events: this.activity.listPortalEvents
        ? await this.activity.listPortalEvents(75, 75)
        : await this.activity.listEvents(150),
      users: this.oauth.listUsers ? await this.oauth.listUsers() : [],
    };
  }

  async waitForHostWindow(
    hosts: string[],
    pauseMs?: number,
    budgetDeadlineAt?: number,
  ): Promise<{ ok: true } | { ok: false; retryAfterWaitMs: number }> {
    return this.engine.waitForHostWindow(hosts, pauseMs, budgetDeadlineAt);
  }

  async dispatchFetch(
    rawCallBody: string,
    trace: Record<string, string>,
    preferredSite?: string,
    artifactPolicy?: ArtifactDispatchPolicy,
    robotsBypassHosts?: string[],
  ): Promise<AgentDispatchResult> {
    return this.engine.dispatchFetch(rawCallBody, trace, {
      preferredSite,
      ...(artifactPolicy ? { artifactPolicy } : {}),
      ...(robotsBypassHosts && robotsBypassHosts.length > 0 ? { robotsBypassHosts } : {}),
    });
  }

  async hasPendingJob(jobId: string, siteId: string): Promise<boolean> {
    return this.engine.hasPendingJob(jobId, siteId);
  }

  async verifyPendingJob(jobId: string, jobNonce: string, siteId: string): Promise<boolean> {
    return this.engine.verifyPendingJob(jobId, jobNonce, siteId);
  }

  async authorizeArtifactUpload(params: AuthorizeArtifactUploadParams): Promise<AuthorizeArtifactUploadResult> {
    return this.engine.authorizeArtifactUpload(params);
  }

  async failJob(jobId: string, jobNonce: string, siteId: string, reason: string, permanent = true): Promise<CompleteJobResult> {
    return this.engine.failJob(jobId, jobNonce, siteId, reason, permanent);
  }

  async completeJob(jobId: string, jobNonce: string, siteId: string, bodyText: string): Promise<CompleteJobResult> {
    return this.engine.completeJob(jobId, jobNonce, siteId, bodyText);
  }

  // OAuth 2.1 SQLite RPC methods
  async oauthPutClient(c: OAuthClientRecord): Promise<void> {
    await this.oauth.putClient(c);
  }
  async oauthGetClient(id: string): Promise<OAuthClientRecord | null> {
    return await this.oauth.getClient(id);
  }
  async oauthPutCode(c: OAuthCodeRecord): Promise<void> {
    await this.oauth.putCode(c);
  }
  async oauthConsumeCode(h: string, now: number): Promise<OAuthCodeRecord | null> {
    return await this.oauth.consumeCode(h, now);
  }
  async oauthPutTokenPair(p: {
    grantId: string;
    accessHash: string;
    refreshHash: string;
    clientId: string;
    clientName: string;
    scopes: string[];
    resource: string;
    createdAt: number;
    accessExpiresAt: number;
    refreshExpiresAt: number;
    userId?: string;
    userRole?: UserRole;
  }): Promise<void> {
    await this.oauth.putTokenPair(p);
  }
  async oauthGetAccessToken(h: string, now: number): Promise<OAuthTokenRecord | null> {
    return await this.oauth.getAccessToken(h, now);
  }
  async oauthConsumeRefreshToken(h: string, now: number): Promise<OAuthTokenRecord | null> {
    return await this.oauth.consumeRefreshToken(h, now);
  }
  async oauthGetRefreshTokenLineageHint(
    h: string,
    now: number,
  ): Promise<{ grantId: string; rotationCounter: number } | null> {
    return (await this.oauth.getRefreshTokenLineageHint?.(h, now)) ?? null;
  }
  async oauthRotateRefreshToken(params: RotateRefreshParams): Promise<RotateRefreshResult> {
    return await this.oauth.rotateRefreshToken(params);
  }
  async oauthListGrants(now: number, userId?: string): Promise<OAuthGrantSummary[]> {
    return await this.oauth.listGrants(now, userId);
  }
  async oauthRevokeGrant(id: string, userId?: string): Promise<boolean> {
    return await this.oauth.revokeGrant(id, userId);
  }
  async oauthCreateCallerKey(k: CallerKeyRow): Promise<void> {
    await this.oauth.createCallerKey?.(k);
  }
  async oauthListCallerKeys(): Promise<CallerKeySummary[]> {
    return (await this.oauth.listCallerKeys?.()) ?? [];
  }
  async oauthRevokeCallerKey(id: string, now: number, actor: string): Promise<boolean> {
    return (await this.oauth.revokeCallerKey?.(id, now, actor)) ?? false;
  }
  async oauthRenameCallerKey(id: string, name: string, now: number, actor: string): Promise<boolean> {
    return (await this.oauth.renameCallerKey?.(id, name, now, actor)) ?? false;
  }
  async oauthResolveCallerKey(params: ResolveCallerKeyParams): Promise<CallerKeyResolution> {
    return (await this.oauth.resolveCallerKey?.(params)) ?? { status: 'invalid' };
  }
  async oauthListCallerKeyEvents(limit: number): Promise<CallerKeyEvent[]> {
    return (await this.oauth.listCallerKeyEvents?.(limit)) ?? [];
  }
  async oauthRecordLegacyCallerTokenUse(batch: LegacyCallerTokenUseBatch): Promise<void> {
    await this.oauth.recordLegacyCallerTokenUse?.(batch);
  }
  async oauthListLegacyCallerTokenUsage(): Promise<LegacyCallerTokenUsage[]> {
    return (await this.oauth.listLegacyCallerTokenUsage?.()) ?? [];
  }
  async oauthRevokeByTokenHash(h: string): Promise<void> {
    await this.oauth.revokeByTokenHash(h);
  }
  async oauthCheckAuthLockout(
    bucket: string,
    now: number,
    maxFailures?: number,
  ): Promise<{ allowed: boolean; retryAfterSec: number }> {
    return await this.oauth.checkAuthLockout(bucket, now, maxFailures);
  }
  async oauthRecordAuthFailure(
    bucket: string,
    now: number,
    windowMs: number,
    maxFailures: number,
  ): Promise<{ allowed: boolean; retryAfterSec: number }> {
    return await this.oauth.recordAuthFailure(bucket, now, windowMs, maxFailures);
  }
  async oauthClearAuthFailures(bucket: string): Promise<void> {
    await this.oauth.clearAuthFailures(bucket);
  }
  async oauthUpsertUser(u: HubUserRecord): Promise<HubUserRecord> {
    if (!this.oauth.upsertUser) return u;
    return await this.oauth.upsertUser(u);
  }
  async oauthGetUser(id: string): Promise<HubUserRecord | null> {
    return this.oauth.getUser ? await this.oauth.getUser(id) : null;
  }
  async oauthListUsers(): Promise<HubUserRecord[]> {
    return this.oauth.listUsers ? await this.oauth.listUsers() : [];
  }
  async oauthCountUsers(): Promise<number> {
    return this.oauth.countUsers ? await this.oauth.countUsers() : 0;
  }
  async oauthUpdateUserRole(id: string, role: UserRole, promotedByOwnerId?: string | null): Promise<boolean> {
    return this.oauth.updateUserRole ? await this.oauth.updateUserRole(id, role, promotedByOwnerId) : false;
  }
  async oauthEnforcePinnedFounderOwners(pinnedOwnerId: string): Promise<number> {
    return this.oauth.enforcePinnedFounderOwners ? await this.oauth.enforcePinnedFounderOwners(pinnedOwnerId) : 0;
  }

  async oauthResolveMcpAccessToken(params: {
    tokenHash: string;
    now: number;
    pinnedOwnerId?: string | null;
  }): Promise<{ token: OAuthTokenRecord | null; user: HubUserRecord | null }> {
    const token = await this.oauth.getAccessToken(params.tokenHash, params.now);
    if (!token) return { token: null, user: null };
    const uid = token.userId ?? 'owner';
    if (uid === 'owner') return { token, user: null };
    if (params.pinnedOwnerId && this.oauth.enforcePinnedFounderOwners) {
      await this.oauth.enforcePinnedFounderOwners(params.pinnedOwnerId);
    }
    const user = this.oauth.getUser ? await this.oauth.getUser(uid) : null;
    return { token, user };
  }

  // Per-user AES-256-GCM MCP Vault SQLite RPC methods
  async vaultListServers(userId: string): Promise<StoredMcpServerRow[]> {
    return await this.mcpVault.listServers(userId);
  }
  async vaultGetServer(userId: string, slugOrDomain: string): Promise<StoredMcpServerRow | null> {
    return await this.mcpVault.getServer(userId, slugOrDomain);
  }
  async vaultUpsertServer(row: StoredMcpServerRow): Promise<void> {
    await this.mcpVault.upsertServer(row);
  }
  async vaultResealServerSecret(
    params: Parameters<NonNullable<McpVaultStore['resealServerSecret']>>[0],
  ): Promise<boolean> {
    if (typeof this.mcpVault.resealServerSecret === 'function') {
      return await this.mcpVault.resealServerSecret(params);
    }
    return false;
  }
  async vaultDeleteServer(userId: string, slug: string): Promise<boolean> {
    return await this.mcpVault.deleteServer(userId, slug);
  }
  async vaultPutOAuthState(row: PendingMcpOAuthStateRow): Promise<void> {
    await this.mcpVault.putOAuthState(row);
  }
  async vaultConsumeOAuthState(stateHash: string, userId: string, now: number): Promise<PendingMcpOAuthStateRow | null> {
    return await this.mcpVault.consumeOAuthState(stateHash, userId, now);
  }

  // Per-user AES-256-GCM Official API Key Vault SQLite RPC methods
  async apiKeyGetEncryptedRow(userId: string, provider: string): Promise<StoredUserApiKeyRow | null> {
    return await this.apiKeyVault.getEncryptedRow(userId, provider);
  }
  async apiKeyPutEncryptedRow(row: StoredUserApiKeyRow): Promise<void> {
    await this.apiKeyVault.putEncryptedRow(row);
  }
  async apiKeyListUserKeys(userId: string): Promise<PublicUserApiKeySummary[]> {
    return await this.apiKeyVault.listUserKeys(userId);
  }
  async apiKeyDeleteUserKey(userId: string, provider: string): Promise<boolean> {
    return await this.apiKeyVault.deleteUserKey(userId, provider);
  }
  // `hub_secrets` + `access_policies`/`mcp_server_shares` RPCs. Names match HubSecretsStore / AccessPolicyStore so the
  // stub itself satisfies those ports (hub/src/hub-secrets.ts, hub/src/access-policy.ts).
  async listHubSecretRows(): Promise<HubSecretRow[]> {
    return await this.hubSecrets.listHubSecretRows();
  }
  async putHubSecretRow(row: HubSecretRow): Promise<void> {
    await this.hubSecrets.putHubSecretRow(row);
  }
  async deleteHubSecretRow(name: string): Promise<boolean> {
    return await this.hubSecrets.deleteHubSecretRow(name);
  }
  // `agent_node_tokens` RPCs (hub/src/node-tokens.ts). Names match NodeTokenStore so the stub satisfies it directly.
  async listNodeTokenRows(): Promise<NodeTokenSummary[]> {
    return await this.nodeTokens.listNodeTokenRows();
  }
  async putNodeTokenRow(row: NodeTokenRow): Promise<void> {
    await this.nodeTokens.putNodeTokenRow(row);
  }
  async deleteNodeTokenRow(siteId: string): Promise<boolean> {
    return await this.nodeTokens.deleteNodeTokenRow(siteId);
  }
  async lookupNodeToken(tokenHash: string, siteHint: string): Promise<NodeTokenLookup> {
    return await this.nodeTokens.lookupNodeToken(tokenHash, siteHint);
  }
  /** Closes the live sockets of one site on this shard; used when its dashboard token is revoked or rotated. */
  async retireNodeSite(siteId: string, reason: string): Promise<number> {
    return this.engine.retireSite(siteId, reason);
  }
  async listAccessPolicyRules(): Promise<AccessPolicyRuleRow[]> {
    return await this.accessPolicy.listAccessPolicyRules();
  }
  async putAccessPolicyRule(row: AccessPolicyRuleRow): Promise<void> {
    await this.accessPolicy.putAccessPolicyRule(row);
  }
  async deleteAccessPolicyRule(subject: string, resource: string): Promise<boolean> {
    return await this.accessPolicy.deleteAccessPolicyRule(subject, resource);
  }
  async listMcpServerShares(): Promise<McpServerShareRow[]> {
    return await this.accessPolicy.listMcpServerShares();
  }
  async putMcpServerShare(row: McpServerShareRow): Promise<void> {
    await this.accessPolicy.putMcpServerShare(row);
  }
  async deleteMcpServerShare(ownerUserId: string, slug: string, subject: string): Promise<boolean> {
    return await this.accessPolicy.deleteMcpServerShare(ownerUserId, slug, subject);
  }

  async getHubSetting(key: string): Promise<string | null> {
    return await this.settings.getSetting(key);
  }
  async setHubSetting(key: string, value: string): Promise<void> {
    await this.settings.setSetting(key, value);
  }

  override async webSocketMessage(ws: WebSocket, message: string | ArrayBuffer): Promise<void> {
    if (typeof message !== 'string' || message === 'ping' || message.length > 2048) return;
    try {
      const msg = JSON.parse(message) as {
        type?: string;
        version?: string;
        arch?: string;
        goVersion?: string;
        browserVersion?: string;
        browserSandbox?: string | boolean;
        capabilities?: string[];
        maxJobs?: number;
        reconnectAttempt?: number;
      };
      if (msg.type === 'agent_hello' || msg.type === 'hello') {
        const updated = this.engine.updateAgentHello(ws as unknown as HubSocketLike, msg);
        const att = updated ?? (ws.deserializeAttachment() as AgentAttachment | null);
        const evName = (msg.reconnectAttempt ?? 0) > 0 ? 'agent_reconnected' : 'agent_ready';
        const nowMs = Date.now();
        const lastHelloAt = this.helloLogBySocket.get(ws) ?? 0;
        // Rate-limit `agent_hello` ring-buffer writes per socket, log at `'info'` so agents cannot flush the
        // `'warn'`/`'error'` security ring, and spread `...msg` FIRST so `msg.siteId` never overwrites verified `att.siteId`!
        if (nowMs - lastHelloAt >= 60_000) {
          this.helloLogBySocket.set(ws, nowMs);
          console.info(JSON.stringify({ ...msg, event: evName, siteId: att?.siteId }));
          await this.activity.recordEvent({
            level: 'info',
            category: 'agent',
            event: evName,
            summary: `Remote node "${att?.siteId ?? 'unknown'}" reported ${evName} (${att?.version ? `v${att.version}, ` : ''}${msg.goVersion ?? 'go'}, ${msg.arch ?? ''})`,
            details: sanitizeDetails({ ...msg, siteId: att?.siteId }),
          });
        }
      } else if (msg.type === 'tracker_list_ack') {
        this.engine.noteTrackerListAck(ws as unknown as HubSocketLike, msg.version);
      }
    } catch {
      // ignore malformed frames
    }
  }

  override async webSocketClose(ws: WebSocket, code: number, reason: string): Promise<void> {
    const att = ws.deserializeAttachment() as AgentAttachment | null;
    this.engine.handleDisconnect(ws as unknown as HubSocketLike, reason || `closed_${code}`);
    if (att?.siteId && !att.replaced) {
      await this.activity.recordEvent({
        level: 'warn',
        category: 'agent',
        event: 'agent_ws_closed',
        summary: `Remote node "${att.siteId}" WebSocket closed (code ${code})`,
        details: { siteId: att.siteId, code, reason },
      });
    }
  }

  override async webSocketError(ws: WebSocket): Promise<void> {
    this.engine.handleDisconnect(ws as unknown as HubSocketLike, 'ws_error');
  }
}
