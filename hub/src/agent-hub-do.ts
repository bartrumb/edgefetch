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
  purgeMcpServerShares,
} from './access-policy';
import {
  ACTIVITY_SQLITE_SCHEMA,
  type ActivityStore,
  createSqliteActivityStore,
  type HubEventInput,
  type HubEventRecord,
  type McpClientActivity,
  type McpTurnRecordInput,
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
  type FleetView,
  type HostHealthRecord,
  type HubSocketLike,
  type NodeHello,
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
  type ApiKeyRows,
  createSqliteApiKeyRows,
  type PublicUserApiKeySummary,
  type StoredUserApiKeyRow,
} from './api-key-store';
import type {
  CallerKeyEvent,
  CallerKeyResolution,
  CallerKeyRow,
  CallerKeySummary,
  LegacyCallerTokenUsage,
  LegacyCallerTokenUseBatch,
  ResolveCallerKeyParams,
} from './caller-keys';
import {
  buildNodeBotAuthClearFrame,
  buildNodeBotAuthFrame,
  isSecureOrLoopbackOrigin,
} from './bot-auth';
import { createSqliteHubSettingsStore, HUB_SETTINGS_SQLITE_SCHEMA, type HubSettingsStore } from './dev-telemetry';
import type { Env } from './env';
import {
  applyHubSecretOverlay,
  createSqliteHubSecretsStore,
  HUB_SECRETS_SQLITE_SCHEMA,
  type HubSecretRow,
  type HubSecretsStore,
  invalidateHubSecretsCache,
} from './hub-secrets';
import {
  type McpVaultStore,
  type PendingMcpOAuthStateRow,
  type StoredMcpServerRow,
} from './mcp-vault';
import { createSqliteMcpVaultStore, MCP_VAULT_SQLITE_SCHEMA } from './mcp-vault-store';
import type { RelayOptions, RelayReplyBody, RelayRequestBody } from './node-relay';
import {
  createSqliteNodeTokenStore,
  type NodeTokenLookup,
  type NodeTokenRow,
  type NodeTokenStore,
  type NodeTokenSummary,
} from './node-tokens';
import {
  type ActiveRefreshToken,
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
} from './tracker-list';
import { callCoreWasm } from './wasm-bridge';

const DAILY_CLEANUP_INTERVAL_MS = 24 * 60 * 60_000;

export class AgentHubDO extends DurableObject<Env> {
  private readonly engine: AgentHubEngine;
  private readonly oauth: OAuthStore;
  private readonly mcpVault: McpVaultStore;
  private readonly apiKeyVault: ApiKeyRows;
  private readonly activity: ActivityStore;
  private readonly settings: HubSettingsStore;
  private readonly hubSecrets: HubSecretsStore;
  private readonly nodeTokens: NodeTokenStore;
  private readonly accessPolicy: AccessPolicyStore;
  private readonly helloLogBySocket = new WeakMap<WebSocket, number>();
  private trackerHydrated = false;
  private trackerHydrateRetryAt = 0;
  private lastHubOrigin: string | null = null;
  private readonly secretsCacheKey = {};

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
    });

    let selfHost: string | undefined;
    if (env.EDGEFETCH_PUBLIC_ORIGIN) {
      try {
        const pubU = new URL(env.EDGEFETCH_PUBLIC_ORIGIN);
        selfHost = pubU.hostname;
        if (isSecureOrLoopbackOrigin(pubU.origin)) {
          this.lastHubOrigin = pubU.origin;
        }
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
    this.oauth = createSqliteOAuthStore(this.ctx.storage.sql as unknown as SqlStorageLike, env);
    this.mcpVault = createSqliteMcpVaultStore(this.ctx.storage.sql as unknown as SqlStorageLike);
    this.apiKeyVault = createSqliteApiKeyRows(this.ctx.storage.sql as unknown as SqlStorageLike);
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
            await this.syncTrackerList(refreshed.current.meta.version, buildTrackerListWsFrames(refreshed.current));
            await Promise.resolve(
              this.activity.recordEvent(
                callCoreWasm<HubEventInput>('tracker_list_event', {
                  version: refreshed.current.meta.version,
                  hosts: refreshed.current.meta.hostCount,
                }),
              ),
            ).catch(() => undefined);
          }
        }
      }
    }

    await this.ctx.storage.setAlarm(now + DAILY_CLEANUP_INTERVAL_MS);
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
    this.engine.setTrackerListBroadcast(stored.meta.version, buildTrackerListWsFrames(stored));
  }

  async syncTrackerList(version: string | null, frames: string[]): Promise<void> {
    this.trackerHydrated = true;
    this.trackerHydrateRetryAt = 0;
    this.engine.setTrackerListBroadcast(version, frames);
  }

  private async resolveBotAuthFrame(
    origin: string,
    overrideKey?: string | null,
  ): Promise<{ ok: true; frame: string | null } | { ok: false }> {
    if (!isSecureOrLoopbackOrigin(origin)) return { ok: true, frame: null };
    if (overrideKey !== undefined) {
      return { ok: true, frame: buildNodeBotAuthFrame(overrideKey ?? undefined, origin) };
    }
    let effectiveEnv: Env = this.env;
    if (typeof this.env.VAULT_MASTER_KEY === 'string' && this.env.VAULT_MASTER_KEY) {
      try {
        effectiveEnv = await applyHubSecretOverlay(this.env, this.hubSecrets, this.env.VAULT_MASTER_KEY, {
          cacheKey: this.secretsCacheKey,
        });
      } catch {
        return { ok: false };
      }
    }
    return { ok: true, frame: buildNodeBotAuthFrame(effectiveEnv.BOT_SIGNING_PRIVATE_KEY, origin) };
  }

  private async resolveStoredHubOrigin(): Promise<string | null> {
    if (this.lastHubOrigin && isSecureOrLoopbackOrigin(this.lastHubOrigin)) {
      return this.lastHubOrigin;
    }
    const stored = await this.settings.getSetting('bot_auth_hub_origin').catch(() => null);
    if (stored && isSecureOrLoopbackOrigin(stored)) {
      this.lastHubOrigin = stored;
      return stored;
    }
    return null;
  }

  /** Broadcasts the hub's current Web Bot Auth signing frame (or clear frame) to every connected node on this shard. */
  async syncBotAuth(overrideKey?: string | null): Promise<void> {
    const origin = await this.resolveStoredHubOrigin();
    if (!origin) return;
    invalidateHubSecretsCache();
    const resolved = await this.resolveBotAuthFrame(origin, overrideKey);
    if (!resolved.ok) return;
    const frame = resolved.frame ?? buildNodeBotAuthClearFrame();
    for (const ws of this.ctx.getWebSockets()) {
      try {
        ws.send(frame);
      } catch {
        // socket closing or closed
      }
    }
  }

  override async fetch(request: Request): Promise<Response> {
    if (request.headers.get('upgrade')?.toLowerCase() !== 'websocket') {
      return Response.json({ error: 'upgrade_required' }, { status: 426 });
    }
    await this.ensureTrackerListHydrated();
    const { headers } = request;
    let reqOrigin = '';
    const configured = this.env.EDGEFETCH_PUBLIC_ORIGIN?.trim();
    if (configured && isSecureOrLoopbackOrigin(configured)) {
      reqOrigin = new URL(configured).origin;
    } else {
      try {
        const parsed = new URL(request.url).origin;
        if (isSecureOrLoopbackOrigin(parsed)) reqOrigin = parsed;
      } catch {
        // leave reqOrigin empty
      }
    }
    if (reqOrigin && reqOrigin !== this.lastHubOrigin) {
      this.lastHubOrigin = reqOrigin;
      await this.settings.setSetting('bot_auth_hub_origin', reqOrigin).catch(() => undefined);
    }
    const resolvedAuth = reqOrigin ? await this.resolveBotAuthFrame(reqOrigin) : { ok: true as const, frame: null };
    const botAuthFrame = resolvedAuth.ok ? resolvedAuth.frame : null;
    const pair = new WebSocketPair();
    const [client, server] = Object.values(pair);
    await this.admitNode(
      server,
      (headers.get('x-verified-site') ?? '').trim().toLowerCase(),
      {
        arch: headers.get('x-agent-arch'),
        version: headers.get('x-agent-version'),
        browserVersion: headers.get('x-agent-browser-version'),
        browserSandbox: headers.get('x-agent-browser-sandbox'),
        browserConfinement: headers.get('x-agent-browser-confinement'),
        publicIp: headers.get('x-verified-ip') ?? headers.get('cf-connecting-ip'),
        capabilities: headers.get('x-agent-capabilities')?.split(',') ?? null,
        maxJobs: headers.get('x-agent-max-jobs'),
      },
      botAuthFrame,
    );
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

  private async admitNode(server: WebSocket, siteId: string, hello: NodeHello, botAuthFrame: string | null = null): Promise<void> {
    this.ctx.acceptWebSocket(server, [`site:${siteId}`]);
    const socket = server as unknown as HubSocketLike;
    const att = this.engine.registerAgent(socket, siteId, hello);
    server.send(JSON.stringify({ type: 'hello', siteId: att.siteId }));
    if (botAuthFrame) server.send(botAuthFrame);
    this.engine.sendCurrentTrackerListToSocket(socket);
    await this.activity.recordEvent(callCoreWasm<HubEventInput>('node_event', { siteId: att.siteId, arch: att.arch, version: att.version }));
  }

  async listAgents(): Promise<FleetView> {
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

  async recordHubEvents(events: HubEventInput[]): Promise<void> {
    await this.activity.recordEvents(events);
  }

  async clearHubEvents(): Promise<void> {
    await this.activity.clearEvents();
  }

  async recordMcpCall(params: {
    principal: string;
    authType: 'oauth' | 'bearer_token' | 'caller_key';
    userAgent: string;
    method: string;
    now?: number;
    bounded?: boolean;
  }): Promise<void> {
    await this.activity.recordMcpCall(params);
  }

  async recordMcpTurn(params: McpTurnRecordInput): Promise<void> {
    await this.activity.recordMcpTurn(params);
  }

  async getPortalState(now: number): Promise<
    FleetView & {
      affinities: AffinityPin[];
      grants: OAuthGrantSummary[];
      mcpClients: McpClientActivity[];
      events: HubEventRecord[];
      users: HubUserRecord[];
    }
  > {
    await this.ensureTrackerListHydrated();
    const fleet = this.engine.listAgents();
    return {
      ...fleet,
      affinities: this.engine.listAffinities(),
      grants: await this.oauth.listGrants(now),
      mcpClients: await this.activity.listMcpClients(),
      events: await this.activity.listPortalEvents(75, 75),
      users: await this.oauth.listUsers(),
    };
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
  async oauthGetRefreshTokenLineageHint(h: string, now: number, confidentialClient?: boolean): Promise<ActiveRefreshToken | null> {
    return await this.oauth.getRefreshTokenLineageHint(h, now, confidentialClient);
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
    await this.oauth.createCallerKey(k);
  }
  async oauthListCallerKeys(): Promise<CallerKeySummary[]> {
    return await this.oauth.listCallerKeys();
  }
  async oauthRevokeCallerKey(id: string, now: number, actor: string): Promise<boolean> {
    return await this.oauth.revokeCallerKey(id, now, actor);
  }
  async oauthRenameCallerKey(id: string, name: string, now: number, actor: string): Promise<boolean> {
    return await this.oauth.renameCallerKey(id, name, now, actor);
  }
  async oauthResolveCallerKey(params: ResolveCallerKeyParams): Promise<CallerKeyResolution> {
    return await this.oauth.resolveCallerKey(params);
  }
  async oauthListCallerKeyEvents(limit: number): Promise<CallerKeyEvent[]> {
    return await this.oauth.listCallerKeyEvents(limit);
  }
  async oauthRecordLegacyCallerTokenUse(batch: LegacyCallerTokenUseBatch): Promise<void> {
    await this.oauth.recordLegacyCallerTokenUse(batch);
  }
  async oauthListLegacyCallerTokenUsage(): Promise<LegacyCallerTokenUsage[]> {
    return await this.oauth.listLegacyCallerTokenUsage();
  }
  async oauthRevokeByTokenHash(h: string): Promise<void> {
    await this.oauth.revokeByTokenHash(h);
  }
  async oauthFindTokenClient(h: string): Promise<{ grantId: string; clientId: string } | null> {
    return (await this.oauth.findTokenClient?.(h)) ?? null;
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
    return await this.oauth.upsertUser(u);
  }
  async oauthGetUser(id: string): Promise<HubUserRecord | null> {
    return await this.oauth.getUser(id);
  }
  async oauthListUsers(): Promise<HubUserRecord[]> {
    return await this.oauth.listUsers();
  }
  async oauthEnforcePinnedFounderOwners(pinnedOwnerId: string): Promise<number> {
    return await this.oauth.enforcePinnedFounderOwners(pinnedOwnerId);
  }

  async oauthResolveMcpAccessToken(
    params: Parameters<OAuthStore['resolveMcpAccessToken']>[0],
  ): Promise<{ token: OAuthTokenRecord | null; user: HubUserRecord | null }> {
    return await this.oauth.resolveMcpAccessToken(params);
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
    params: Parameters<McpVaultStore['resealServerSecret']>[0],
  ): Promise<boolean> {
    return await this.mcpVault.resealServerSecret(params);
  }
  async vaultDeleteServer(userId: string, slug: string): Promise<boolean> {
    const deleted = await this.mcpVault.deleteServer(userId, slug);
    if (deleted) {
      await purgeMcpServerShares(this.accessPolicy, { ownerUserId: userId, slug });
    }
    return deleted;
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
    if (row.name === 'BOT_SIGNING_PRIVATE_KEY') {
      invalidateHubSecretsCache();
    }
  }
  async deleteHubSecretRow(name: string): Promise<boolean> {
    const deleted = await this.hubSecrets.deleteHubSecretRow(name);
    if (deleted && name === 'BOT_SIGNING_PRIVATE_KEY') {
      invalidateHubSecretsCache();
    }
    return deleted;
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
      const msg = JSON.parse(message) as NodeHello & { type?: string };
      if (msg.type === 'agent_hello' || msg.type === 'hello') {
        const updated = this.engine.updateAgentHello(ws as unknown as HubSocketLike, msg);
        const att = updated ?? (ws.deserializeAttachment() as AgentAttachment | null);
        const nowMs = Date.now();
        // At most one entry a minute, so that a node cannot fill the log.
        if (att && nowMs - (this.helloLogBySocket.get(ws) ?? 0) >= 60_000) {
          this.helloLogBySocket.set(ws, nowMs);
          const ready = callCoreWasm<HubEventInput>('node_ready_event', { siteId: att.siteId, version: att.version, hello: msg });
          console.info(JSON.stringify({ ...ready.details, event: ready.event }));
          await this.activity.recordEvent(ready);
        }
      } else if (msg.type === 'tracker_list_ack') {
        this.engine.updateAgentHello(ws as unknown as HubSocketLike, { trackerListVersion: msg.version });
      } else if (msg.type === 'bot_auth_ack') {
        this.engine.updateAgentHello(ws as unknown as HubSocketLike, { capabilities: msg.capabilities });
      }
    } catch {
      // ignore malformed frames
    }
  }

  override async webSocketClose(ws: WebSocket, code: number, reason: string): Promise<void> {
    const att = ws.deserializeAttachment() as AgentAttachment | null;
    this.engine.handleDisconnect(ws as unknown as HubSocketLike, reason || `closed_${code}`);
    if (att?.siteId && !att.replaced) {
      await this.activity.recordEvent(callCoreWasm<HubEventInput>('node_event', { siteId: att.siteId, left: true, code, reason }));
    }
  }

  override async webSocketError(ws: WebSocket): Promise<void> {
    this.engine.handleDisconnect(ws as unknown as HubSocketLike, 'ws_error');
  }
}
