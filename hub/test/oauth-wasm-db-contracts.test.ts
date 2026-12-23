import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

import { sha256Base64Url } from '../src/bytes.ts';
import { createSqliteCallerKeyMethods, generateCallerKey } from '../src/caller-keys.ts';
import { checkLiveUser, mintSessionJwt, sealGitHubUserAccessToken, verifySessionJwt } from '../src/github-auth.ts';
import {
  authorizeMcpRequest,
  authorizeRawCallerRequest,
  createAdminSessionValue,
  createSqliteOAuthStore,
  OAUTH_SQLITE_SCHEMA,
  runWithCallerAuthContext,
  verifyAdminSessionCookie,
  verifyLiveAdminSession,
} from '../src/oauth.ts';
import { mintRefreshToken } from '../src/oauth/refresh.ts';
import { sqlStorage } from './support/stores.ts';

function openTestOAuthDb() {
  const db = new DatabaseSync(':memory:');
  db.exec(OAUTH_SQLITE_SCHEMA);
  const sql = sqlStorage(db);
  const store = createSqliteOAuthStore(sql);
  const callerKeys = createSqliteCallerKeyMethods(sql);
  return { db, sql, store, callerKeys };
}

test('SQLite -> TypeScript -> Go WASM handles legacy NULLs, numeric github_id affinity, now=0, and float timestamps', async () => {
  const { db, store } = openTestOAuthDb();
  const baseNow = 1_700_000_000_000;

  // Bind SQLite INTEGER 100n into TEXT column github_id and explicit NULLs for optional columns to test SQLite dynamic affinity.
  db.prepare(
    `INSERT INTO users
      (user_id, github_id, github_login, avatar_url, role, promoted_by_owner_id, session_epoch, disabled, admitted_via, admitted_org, encrypted_gh_token, org_verified_at, created_at, last_login_at)
     VALUES (?, ?, ?, NULL, ?, NULL, 1, 0, NULL, NULL, NULL, NULL, ?, ?)`,
  ).run('gh_100', 100n, 'founder', 'owner', baseNow, baseNow);

  const loaded = await store.getUser('gh_100');
  assert.ok(loaded);
  assert.equal(loaded.githubId, '100');
  assert.equal(loaded.role, 'owner');

  // Insert an authorization code and refresh row with NULL used_at and fractional timestamps.
  const codeHash = await sha256Base64Url('efc_legacy_code');
  db.prepare(
    `INSERT INTO oauth_codes
      (code_hash, client_id, client_name, redirect_uri, code_challenge, scopes_json, resource, user_id, user_role, expires_at)
     VALUES (?, ?, ?, ?, ?, ?, ?, '', '', ?)`,
  ).run(codeHash, 'cli_1', 'Legacy CLI', 'http://127.0.0.1:8080/cb', 'a'.repeat(43), '["crawl:read"]', 'https://hub.example.com/mcp', 90_000.5);

  const consumed = await store.consumeCode(codeHash, 0);
  assert.ok(consumed);
  assert.equal(consumed.userId, 'owner');
  assert.equal(consumed.userRole, 'owner');
  assert.deepEqual(consumed.scopes, ['crawl:read']);

  const refreshHash = await sha256Base64Url('efr_legacy_refresh');
  db.prepare(
    `INSERT INTO oauth_tokens
      (token_hash, grant_id, kind, client_id, client_name, scopes_json, resource, user_id, user_role, used_at, rotation_counter, created_at, expires_at)
     VALUES (?, ?, 'refresh', ?, ?, ?, ?, ?, ?, NULL, 0, ?, ?)`,
  ).run(
    refreshHash,
    'grant_legacy_1',
    'cli_1',
    'Legacy CLI',
    '["crawl:read"]',
    'https://hub.example.com/mcp',
    'gh_100',
    'owner',
    baseNow + 0.25,
    baseNow + 60_000.75,
  );

  // Float now must truncate cleanly rather than failing Go int64 JSON unmarshaling.
  const hint = await store.getRefreshTokenLineageHint(refreshHash, baseNow + 100.75);
  assert.ok(hint);
  assert.equal(hint.grantId, 'grant_legacy_1');
  assert.equal(hint.userId, 'gh_100');

  const rotated = await store.rotateRefreshToken({
    refreshHash,
    clientId: 'cli_1',
    nextAccessHash: await sha256Base64Url('efa_next_1'),
    nextRefreshHash: await sha256Base64Url('efr_next_1'),
    now: baseNow + 200.75,
    accessExpiresAt: baseNow + 3_600_000.5,
    refreshExpiresAt: baseNow + 86_400_000.5,
    expectedRotationCounter: 0,
  });
  assert.equal(rotated.ok, true);
  if (rotated.ok) {
    assert.equal(rotated.userId, 'gh_100');
    assert.equal(rotated.userRole, 'owner');
    assert.equal(rotated.rotationCounter, 1);
  }

  // Lockouts must also tolerate float timestamps across SQLite -> Go WASM.
  const firstFail = await store.recordAuthFailure('admin:198.51.100.9', baseNow + 0.9, 60_000.5, 5);
  assert.equal(firstFail.allowed, true);
  const check = await store.checkAuthLockout('admin:198.51.100.9', baseNow + 10.4, 5);
  assert.equal(check.allowed, true);
});

test('OAuth refresh-token security state machine: replay, lineage replay, wrong-client isolation, disabled user, and slow_down', async () => {
  const { db, store } = openTestOAuthDb();
  const now = 1_700_000_000_000;
  const secret = 's'.repeat(32);
  const ghEnv = {
    SESSION_SECRET: secret,
    GITHUB_CLIENT_ID: 'Iv_test_client',
    GITHUB_CLIENT_SECRET: 'g'.repeat(24),
    GITHUB_OWNER_ID: '100',
    SIGNUP_MODE: 'open',
  };

  await runWithCallerAuthContext(async () => {
    await store.upsertUser({
      userId: 'gh_200',
      githubId: '200',
      githubLogin: 'alice',
      role: 'member',
      admittedVia: 'open',
      createdAt: now,
      lastLoginAt: now,
      mutationKind: 'oauth_login_new',
    });

    const grantId = 'grant_0123456789abcdef';
    const r0 = await mintRefreshToken(secret, grantId, 0, 'cli_1');
    const r0Hash = await sha256Base64Url(r0);
    await store.putTokenPair({
      grantId,
      clientId: 'cli_1',
      clientName: 'Alice CLI',
      scopes: ['crawl:read', 'mcp:call'],
      resource: 'https://hub.example.com/mcp',
      userId: 'gh_200',
      userRole: 'member',
      accessHash: await sha256Base64Url('efa_0'),
      accessExpiresAt: now + 3_600_000,
      refreshHash: r0Hash,
      refreshExpiresAt: now + 86_400_000,
      createdAt: now,
    });

    // 1. Wrong client presenting valid refresh token must fail WITHOUT revoking grant.
    const wrongCli = await store.rotateRefreshToken({
      refreshHash: r0Hash,
      clientId: 'cli_attacker',
      nextAccessHash: await sha256Base64Url('efa_bad'),
      nextRefreshHash: await sha256Base64Url('efr_bad'),
      now: now + 1000,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
    });
    assert.equal(wrongCli.ok, false);
    assert.ok(await store.getRefreshTokenLineageHint(r0Hash, now + 1000), 'wrong client must not revoke victim grant');

    // 2. Legitimate rotation gen 0 -> gen 1 succeeds.
    const r1 = await mintRefreshToken(secret, grantId, 1, 'cli_1');
    const r1Hash = await sha256Base64Url(r1);
    const rot1 = await store.rotateRefreshToken({
      refreshHash: r0Hash,
      clientId: 'cli_1',
      nextAccessHash: await sha256Base64Url('efa_1'),
      nextRefreshHash: r1Hash,
      now: now + 2000,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
      expectedRotationCounter: 0,
    });
    assert.equal(rot1.ok, true);

    // 3. Replaying used r0 under WRONG client must NOT revoke victim grant.
    const wrongReplay = await store.rotateRefreshToken({
      refreshHash: r0Hash,
      clientId: 'cli_attacker',
      nextAccessHash: await sha256Base64Url('efa_bad2'),
      nextRefreshHash: await sha256Base64Url('efr_bad2'),
      now: now + 3000,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
    });
    assert.equal(wrongReplay.ok, false);
    assert.ok(await store.getRefreshTokenLineageHint(r1Hash, now + 3000), 'wrong client replay must not revoke victim grant');

    // 4. Delete the refresh_used row from SQLite and replay r0 via signed lineage claim -> MUST STILL REVOKE grant!
    db.prepare("DELETE FROM oauth_tokens WHERE kind = 'refresh_used'").run();
    const lineageReplay = await store.rotateRefreshToken({
      refreshHash: r0Hash,
      clientId: 'cli_1',
      nextAccessHash: await sha256Base64Url('efa_bad3'),
      nextRefreshHash: await sha256Base64Url('efr_bad3'),
      now: now + 4000,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
      claimedGrantId: grantId,
      claimedGeneration: 0,
    });
    assert.equal(lineageReplay.ok, false);
    if (!lineageReplay.ok) assert.equal(lineageReplay.replayDetected, true);
    assert.equal(await store.getRefreshTokenLineageHint(r1Hash, now + 4000), null, 'lineage replay must revoke entire grant');

    // 5. Rate-limit slow_down after 6 rotations within 60s window does not revoke grant.
    const rlGrant = 'grant_ratelimit_test_1';
    let curRefreshHash = await sha256Base64Url('efr_rl_0');
    await store.putTokenPair({
      grantId: rlGrant,
      clientId: 'cli_1',
      clientName: 'Alice CLI',
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      userId: 'gh_200',
      userRole: 'member',
      accessHash: await sha256Base64Url('efa_rl_0'),
      accessExpiresAt: now + 3_600_000,
      refreshHash: curRefreshHash,
      refreshExpiresAt: now + 86_400_000,
      createdAt: now,
    });
    for (let i = 1; i <= 6; i++) {
      const nextHash = await sha256Base64Url(`efr_rl_${i}`);
      const res = await store.rotateRefreshToken({
        refreshHash: curRefreshHash,
        clientId: 'cli_1',
        nextAccessHash: await sha256Base64Url(`efa_rl_${i}`),
        nextRefreshHash: nextHash,
        now: now + i * 1000,
        accessExpiresAt: now + 3_600_000,
        refreshExpiresAt: now + 86_400_000,
      });
      assert.equal(res.ok, true, `rotation #${i} should succeed`);
      curRefreshHash = nextHash;
    }
    const seventh = await store.rotateRefreshToken({
      refreshHash: curRefreshHash,
      clientId: 'cli_1',
      nextAccessHash: await sha256Base64Url('efa_rl_7'),
      nextRefreshHash: await sha256Base64Url('efr_rl_7'),
      now: now + 7000,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
    });
    assert.equal(seventh.ok, false);
    if (!seventh.ok) {
      assert.equal(seventh.error, 'slow_down');
      assert.ok((seventh.retryAfterSec ?? 0) >= 1);
    }
    assert.ok(await store.getRefreshTokenLineageHint(curRefreshHash, now + 7000), 'slow_down must keep active grant');

    // 6. Disabling user immediately revokes refresh on next rotation attempt (after window passes).
    db.prepare('UPDATE users SET disabled = 1 WHERE user_id = ?').run('gh_200');
    const afterDisable = await store.rotateRefreshToken({
      refreshHash: curRefreshHash,
      clientId: 'cli_1',
      nextAccessHash: await sha256Base64Url('efa_rl_8'),
      nextRefreshHash: await sha256Base64Url('efr_rl_8'),
      now: now + 120_000,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
    });
    assert.equal(afterDisable.ok, false);
    assert.equal(await store.getRefreshTokenLineageHint(curRefreshHash, now + 120_000), null, 'disabled user refresh must revoke grant');
  }, undefined, ghEnv);
});

test('Open-tier quota floods cannot evict owner or allowlisted grants and codes', async () => {
  const { db, store } = openTestOAuthDb();
  const now = 1_700_000_000_000;
  const ghEnv = {
    SESSION_SECRET: 's'.repeat(32),
    GITHUB_CLIENT_ID: 'Iv_test_client',
    GITHUB_CLIENT_SECRET: 'g'.repeat(24),
    GITHUB_OWNER_ID: '100',
    SIGNUP_MODE: 'open',
  };

  await runWithCallerAuthContext(async () => {
    await store.upsertUser({
      userId: 'gh_300',
      githubId: '300',
      githubLogin: 'openuser',
      role: 'member',
      admittedVia: 'open',
      createdAt: now,
      lastLoginAt: now,
      mutationKind: 'oauth_login_new',
    });

    // Seed owner token pair + owner pending code.
    const ownerAccessHash = await sha256Base64Url('efa_owner_keep');
    await store.putTokenPair({
      grantId: 'grant_owner_keep',
      clientId: 'cli_owner',
      clientName: 'Owner CLI',
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      userId: 'owner',
      userRole: 'owner',
      accessHash: ownerAccessHash,
      accessExpiresAt: now + 3_600_000,
      refreshHash: await sha256Base64Url('efr_owner_keep'),
      refreshExpiresAt: now + 86_400_000,
      createdAt: now,
    });
    const ownerCodeHash = await sha256Base64Url('efc_owner_keep');
    await store.putCode({
      codeHash: ownerCodeHash,
      clientId: 'cli_owner',
      clientName: 'Owner CLI',
      redirectUri: 'http://127.0.0.1:8080/cb',
      codeChallenge: 'a'.repeat(43),
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      userId: 'owner',
      userRole: 'owner',
      expiresAt: now + 90_000,
    });

    // Flood open-tier user beyond per-user caps (4 grants, 4 codes).
    for (let i = 0; i < 10; i++) {
      await store.putCode({
        codeHash: await sha256Base64Url(`efc_open_${i}`),
        clientId: 'cli_open',
        clientName: 'Open CLI',
        redirectUri: 'http://127.0.0.1:8080/cb',
        codeChallenge: 'b'.repeat(43),
        scopes: ['crawl:read'],
        resource: 'https://hub.example.com/mcp',
        userId: 'gh_300',
        userRole: 'member',
        expiresAt: now + 90_000 + i,
      });
      await store.putTokenPair({
        grantId: `grant_open_${i}`,
        clientId: 'cli_open',
        clientName: 'Open CLI',
        scopes: ['crawl:read'],
        resource: 'https://hub.example.com/mcp',
        userId: 'gh_300',
        userRole: 'member',
        accessHash: await sha256Base64Url(`efa_open_${i}`),
        accessExpiresAt: now + 3_600_000,
        refreshHash: await sha256Base64Url(`efr_open_${i}`),
        refreshExpiresAt: now + 86_400_000,
        createdAt: now + i,
      });
    }

    const openCodes = (db.prepare("SELECT COUNT(*) AS c FROM oauth_codes WHERE user_id = 'gh_300'").get() as { c: number }).c;
    const openGrants = (db.prepare("SELECT COUNT(DISTINCT grant_id) AS c FROM oauth_tokens WHERE user_id = 'gh_300'").get() as { c: number }).c;
    assert.equal(openCodes, 4, 'open user must be capped at 4 pending codes');
    assert.equal(openGrants, 4, 'open user must be capped at 4 active grants');

    // Owner token and owner code must remain completely untouched.
    const resolved = await store.resolveMcpAccessToken({ tokenHash: ownerAccessHash, now: now + 100 });
    assert.ok(resolved.token, 'owner grant must survive open-tier flood');
    const ownerCode = await store.consumeCode(ownerCodeHash, now + 100);
    assert.ok(ownerCode, 'owner code must survive open-tier flood');
  }, undefined, ghEnv);
});

test('Token/session crypto & caller-key boundaries: fail-closed sealing, AAD user binding, JWT hardening, revocation isolation, and key scopes', async () => {
  const { store, callerKeys } = openTestOAuthDb();
  const now = 1_700_000_000_000;
  const secret = 's'.repeat(32);
  const ghEnv = {
    SESSION_SECRET: secret,
    GITHUB_CLIENT_ID: 'Iv_test_client',
    GITHUB_CLIENT_SECRET: 'g'.repeat(24),
    GITHUB_OWNER_ID: '100',
    GITHUB_ALLOWED_USERS: '@trusted-org',
    SIGNUP_MODE: 'allowlist',
    SAFE_PUBLIC_FETCH: async () => {
      throw new Error('Cross-user AAD failure must prevent any outbound GitHub fetch');
    },
  };

  // 1. sealGitHubUserAccessToken fails closed on empty secret or userId (never encrypts with "undefined").
  await assert.rejects(() => sealGitHubUserAccessToken({ secret, userId: '', accessToken: 'gho_sample' }));
  await assert.rejects(() => sealGitHubUserAccessToken({ secret: '', userId: 'gh_1', accessToken: 'gho_sample' }));

  // 2. Cross-user AAD binding: ciphertext sealed for gh_1 must fail unseal when stored on gh_2.
  const sealedForUser1 = await sealGitHubUserAccessToken({ secret, userId: 'gh_1', accessToken: 'gho_user1_only' });
  assert.ok(sealedForUser1.startsWith('ght1.'));
  await store.upsertUser({
    userId: 'gh_2',
    githubId: '2',
    githubLogin: 'bob',
    role: 'member',
    admittedVia: 'org',
    admittedOrg: 'trusted-org',
    encryptedGhToken: sealedForUser1,
    orgVerifiedAt: now - 600_000,
    createdAt: now - 600_000,
    lastLoginAt: now - 600_000,
    mutationKind: 'oauth_login_new',
  });
  const liveCheck = await checkLiveUser({ store, env: ghEnv, userId: 'gh_2', signingSecret: secret, always: true, now });
  assert.equal(liveCheck.status, 'refused', 'cross-user ciphertext must fail unseal without calling GitHub');

  // 3. Session JWT validation rejects alg=none, tampered payload, overflow ep, and survives 120 auth_failures floods on logout revocation.
  const minted = await mintSessionJwt({ secret, userId: 'owner', role: 'owner', authMethod: 'owner_token', now });
  const verified = await verifySessionJwt(minted.token, secret, now + 1000);
  assert.equal(verified.ok, true);

  const b64u = (v: unknown) => Buffer.from(JSON.stringify(v)).toString('base64url');
  const algNone = `${b64u({ alg: 'none', typ: 'JWT' })}.${b64u({
    iss: 'urn:edgefetch:hub',
    aud: 'urn:edgefetch:admin',
    sub: 'owner',
    jti: 'j1',
    csrf: 'c'.repeat(24),
    role: 'owner',
    ep: 1,
    exp: Math.floor((now + 60_000) / 1000),
  })}.sig`;
  assert.equal((await verifySessionJwt(algNone, secret, now)).ok, false);

  const overflowEp = `${b64u({ alg: 'HS256', typ: 'JWT' })}.${b64u({
    iss: 'urn:edgefetch:hub',
    aud: 'urn:edgefetch:admin',
    sub: 'owner',
    jti: 'j2',
    csrf: 'c'.repeat(24),
    role: 'owner',
    ep: 1e20,
    exp: Math.floor((now + 60_000) / 1000),
  })}.sig`;
  assert.equal((await verifySessionJwt(overflowEp, secret, now)).ok, false);

  // Admin v1 cookie logout revocation must survive 120 brute-force IP buckets in auth_failures.
  const adminSess = await createAdminSessionValue(secret, now);
  const cookieHeader = `ef_admin_session=${adminSess.value}`;
  assert.equal((await verifyAdminSessionCookie(cookieHeader, secret, now + 1000, false)).ok, true);
  await store.recordAuthFailure(`revoked_admin:${await sha256Base64Url(adminSess.csrf)}`, now, 8 * 3_600_000, 1);
  for (let i = 0; i < 120; i++) {
    await store.recordAuthFailure(`admin:2001:db8::${i}`, now + i, 600_000, 5);
  }
  const revokedSess = await verifyLiveAdminSession({ cookieHeader, signingSecret: secret, store, now: now + 2000, secure: false });
  assert.equal(revokedSess.ok, false, 'revoked admin session must never be evicted by auth_failures IP flood');

  // 4. Caller key scopes: fetch-only key allowed on /fetch, 403 insufficient_scope on /mcp and /agents, 401 after revoke.
  const generated = await generateCallerKey();
  callerKeys.createCallerKey({
    id: generated.id,
    name: 'Fetch Only',
    prefix: generated.prefix,
    keyHash: generated.keyHash,
    scopes: ['fetch'],
    createdAt: now,
    createdBy: 'owner',
  });
  const fetchAuth = await authorizeRawCallerRequest({
    request: new Request('https://hub.example.com/fetch', {
      method: 'POST',
      headers: { authorization: `Bearer ${generated.key}` },
    }),
    store,
    scope: 'fetch',
    now,
  });
  assert.equal(fetchAuth.ok, true);

  const agentsDenied = await authorizeRawCallerRequest({
    request: new Request('https://hub.example.com/agents', {
      method: 'GET',
      headers: { authorization: `Bearer ${generated.key}` },
    }),
    store,
    scope: 'admin-read',
    now,
  });
  assert.equal(agentsDenied.ok, false);
  if (!agentsDenied.ok) {
    assert.equal(agentsDenied.status, 403);
    assert.equal(agentsDenied.error, 'insufficient_scope');
  }

  const mcpDenied = await authorizeMcpRequest({
    request: new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: { authorization: `Bearer ${generated.key}` },
    }),
    origin: 'https://hub.example.com',
    store,
    now,
  });
  assert.equal(mcpDenied.ok, false);
  if (!mcpDenied.ok) {
    assert.equal(mcpDenied.status, 403);
    assert.equal(mcpDenied.error, 'insufficient_scope');
  }

  assert.equal(callerKeys.renameCallerKey(generated.id, 'Fetch Key Renamed', now + 1000, 'owner'), true);
  assert.equal(callerKeys.revokeCallerKey(generated.id, now + 2000, 'owner'), true);
  const afterRevoke = await authorizeRawCallerRequest({
    request: new Request('https://hub.example.com/fetch', {
      method: 'POST',
      headers: { authorization: `Bearer ${generated.key}` },
    }),
    store,
    scope: 'fetch',
    now: now + 3000,
  });
  assert.equal(afterRevoke.ok, false);
  if (!afterRevoke.ok) assert.equal(afterRevoke.status, 401);
});
