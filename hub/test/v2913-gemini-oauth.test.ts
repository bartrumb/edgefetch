import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

import { sha256Base64Url } from '../src/bytes.ts';
import { handleMcpRequest } from '../src/mcp.ts';
import {
  ADMIN_COOKIE_NAME,
  createAdminSessionValue,
  createSqliteOAuthStore,
  handleOAuthRoute,
  OAUTH_SQLITE_SCHEMA,
} from '../src/oauth.ts';
import type { SqlStorageLike } from '../src/oauth/types.ts';
import { ACTIVITY_SQLITE_SCHEMA, createSqliteActivityStore } from '../src/activity-log.ts';

test('v2.9.13 Gemini Web confidential OAuth lifecycle, 60s overlap, 30s idempotent grace, DO env fallback, and invalid_token challenge', async () => {
  const OWNER = 'test-owner-secret-0123456789abcdef';
  const SESSION_SECRET = 'test-session-secret-0123456789abcdef';
  const origin = 'https://hub.example.com';
  const allowlist = [
    'oauth-redirect.googleusercontent.com',
    'oauth-redirect-sandbox.googleusercontent.com',
    'oauth-redirect-test.googleusercontent.com',
  ];
  const db = new DatabaseSync(':memory:');
  db.exec(OAUTH_SQLITE_SCHEMA + ACTIVITY_SQLITE_SCHEMA);
  const sql: SqlStorageLike = {
    exec<T = Record<string, unknown>>(q: string, ...b: unknown[]) {
      const s = db.prepare(q);
      const isSel = /^\s*select/i.test(q);
      const rows = isSel ? s.all(...(b as never[])) : (s.run(...(b as never[])), []);
      return { toArray: () => rows as T[] };
    },
  };
  // Pass env directly to createSqliteOAuthStore (matching AgentHubDO constructor) with NO callerAuthAls wrapper.
  const store = createSqliteOAuthStore(sql, {
    SESSION_SECRET,
    CALLER_TOKEN: OWNER,
    GITHUB_CLIENT_ID: 'Iv_test',
    GITHUB_CLIENT_SECRET: 'g'.repeat(24),
    GITHUB_OWNER_ID: '17114576',
  });
  const activity = createSqliteActivityStore(sql);
  let clockMs = 1_700_000_000_000;
  const origDateNow = Date.now;
  Date.now = () => clockMs;
  try {

  const callOAuth = (path: string, init: RequestInit = {}, logRegisterRejections = false) => {
    const req = new Request(origin + path, { redirect: 'manual', ...init });
    return handleOAuthRoute(req, new URL(req.url), {
      store,
      ownerSecret: OWNER,
      sessionSecret: SESSION_SECRET,
      serviceName: 'EdgeFetch Hub',
      redirectAllowlist: allowlist,
      logRegisterRejections,
      now: () => clockMs,
      onEvent: (ev) => activity.recordEvent(ev),
    }) as Promise<Response>;
  };
  const callMcp = (path: string, token?: string) => {
    const headers: Record<string, string> = { 'content-type': 'application/json' };
    if (token) headers.authorization = `Bearer ${token}`;
    const req = new Request(origin + path, {
      method: 'POST',
      headers,
      body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping' }),
    });
    return handleMcpRequest(req, new URL(req.url), {
      serverName: 'edgefetch-hub',
      serverVersion: '2.9.13',
      ownerSecret: OWNER,
      oauthStore: store,
      activity,
      selfHost: 'hub.example.com',
      allowedOrigins: allowlist,
      listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
    });
  };
  const form = (o: Record<string, string>, extraHeaders: Record<string, string> = {}) => ({
    method: 'POST',
    headers: { 'content-type': 'application/x-www-form-urlencoded', 'cf-connecting-ip': '198.51.100.77', ...extraHeaders },
    body: new URLSearchParams(o).toString(),
  });

  // 1. Path-suffixed RFC 8414 discovery metadata advertises none + client_secret_post + client_secret_basic.
  for (const path of [
    '/.well-known/oauth-authorization-server',
    '/.well-known/oauth-authorization-server/mcp',
    '/.well-known/openid-configuration/mcp',
    '/mcp/.well-known/openid-configuration',
  ]) {
    const res = await callOAuth(path);
    assert.equal(res.status, 200, path);
    const meta = (await res.json()) as Record<string, unknown>;
    assert.deepEqual(meta.token_endpoint_auth_methods_supported, ['none', 'client_secret_post', 'client_secret_basic']);
    assert.deepEqual(meta.revocation_endpoint_auth_methods_supported, ['none', 'client_secret_post', 'client_secret_basic']);
  }

  // 2. Gemini 6-URI client_secret_post registration returns secret and stores only its hash.
  const regRes = await callOAuth('/oauth/register', {
    method: 'POST',
    headers: { 'cf-connecting-ip': '198.51.100.77' },
    body: JSON.stringify({
      client_name: 'Gemini',
      token_endpoint_auth_method: 'client_secret_post',
      grant_types: ['authorization_code', 'refresh_token'],
      response_types: ['code'],
      redirect_uris: [
        'https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-gem99',
        'https://oauth-redirect.googleusercontent.com/a/user_bound_custom-mcp-gem99',
        'https://oauth-redirect-sandbox.googleusercontent.com/r/user_bound_custom-mcp-gem99',
        'https://oauth-redirect-sandbox.googleusercontent.com/a/user_bound_custom-mcp-gem99',
        'https://oauth-redirect-test.googleusercontent.com/r/user_bound_custom-mcp-gem99',
        'https://oauth-redirect-test.googleusercontent.com/a/user_bound_custom-mcp-gem99',
      ],
    }),
  });
  assert.equal(regRes.status, 201);
  const reg = (await regRes.json()) as {
    client_id: string;
    client_secret: string;
    client_secret_expires_at: number;
    token_endpoint_auth_method: string;
  };
  assert.equal(reg.token_endpoint_auth_method, 'client_secret_post');
  assert.match(reg.client_secret, /^efs_/);
  assert.equal(reg.client_secret_expires_at, 0);
  const storedClient = await store.getClient(reg.client_id);
  assert.ok(storedClient?.clientSecretHash);
  assert.notEqual(storedClient?.clientSecretHash, reg.client_secret);

  // 3. Consent -> code (with trailing-slash /mcp/ resource).
  const verifier = 'v'.repeat(50);
  const challenge = await sha256Base64Url(verifier);
  const redir = 'https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-gem99';
  const adm = await createAdminSessionValue(SESSION_SECRET, clockMs);
  const page = await callOAuth(
    `/oauth/authorize?response_type=code&client_id=${reg.client_id}&redirect_uri=${encodeURIComponent(redir)}&code_challenge=${challenge}&code_challenge_method=S256&scope=crawl:read%20crawl:fetch&resource=${encodeURIComponent(origin + '/mcp/')}`,
    { headers: { cookie: `${ADMIN_COOKIE_NAME}=${adm.value}` } },
  );
  assert.equal(page.status, 200);
  const html = await page.text();
  const sealed = /name="sealed" value="([^"]+)"/.exec(html)![1]!;
  const csrf = /name="csrf" value="([^"]+)"/.exec(html)![1]!;
  const approve = await callOAuth(
    '/oauth/authorize',
    form({ sealed, csrf, decision: 'approve', owner_token: OWNER }, { cookie: `__Host-ef_oauth_csrf=${csrf}` }),
  );
  assert.equal(approve.status, 302);
  const code = new URL(approve.headers.get('location')!).searchParams.get('code')!;

  // 4. Wrong client_secret on exchange returns 401 invalid_client WITHOUT burning code or leaking secret in logs.
  const warnLogs: string[] = [];
  const origWarn = console.warn;
  console.warn = (...args: unknown[]) => warnLogs.push(args.map(String).join(' '));
  try {
    const badEx = await callOAuth(
      '/oauth/token',
      form({
        grant_type: 'authorization_code',
        code,
        code_verifier: verifier,
        client_id: reg.client_id,
        client_secret: 'efs_bad_secret',
        redirect_uri: redir,
      }),
      true,
    );
    assert.equal(badEx.status, 401);
    const badJson = (await badEx.json()) as { error: string };
    assert.equal(badJson.error, 'invalid_client');
    assert.equal(warnLogs.length, 1);
    assert.match(warnLogs[0]!, /edgefetch\.oauth_token_rejected/);
    assert.equal(warnLogs[0]!.includes('efs_bad_secret'), false);
    assert.equal(warnLogs[0]!.includes(code), false);
    assert.equal(warnLogs[0]!.includes(verifier), false);
  } finally {
    console.warn = origWarn;
  }

  // 5. Valid exchange succeeds using the unburned code.
  const ex = await callOAuth(
    '/oauth/token',
    form({
      grant_type: 'authorization_code',
      code,
      code_verifier: verifier,
      client_id: reg.client_id,
      client_secret: reg.client_secret,
      redirect_uri: redir,
    }),
  );
  assert.equal(ex.status, 200);
  const tok0 = (await ex.json()) as { access_token: string; refresh_token: string };

  // 6. Unauthenticated /mcp returns 401 without error=; invalid bearer returns 401 with error="invalid_token".
  const unauth = await callMcp('/mcp');
  assert.equal(unauth.status, 401);
  assert.equal((unauth.headers.get('www-authenticate') ?? '').includes('error='), false);
  assert.match(unauth.headers.get('www-authenticate') ?? '', /resource_metadata=/);

  const badBearer = await callMcp('/mcp/', 'efa_bogus_expired');
  assert.equal(badBearer.status, 401);
  assert.match(badBearer.headers.get('www-authenticate') ?? '', /error="invalid_token"/);
  assert.match(badBearer.headers.get('www-authenticate') ?? '', /resource_metadata=/);

  // 7. At +55m, proactive refresh rotates R0 -> (A1, R1) and keeps A0 alive for 60s overlap in strictly <= 3 SQLite rows!
  clockMs += 55 * 60_000;
  const r1Res = await callOAuth(
    '/oauth/token',
    form({
      grant_type: 'refresh_token',
      refresh_token: tok0.refresh_token,
      client_id: reg.client_id,
      client_secret: reg.client_secret,
    }),
  );
  assert.equal(r1Res.status, 200);
  const tok1 = (await r1Res.json()) as { access_token: string; refresh_token: string };
  assert.equal((db.prepare('SELECT COUNT(*) AS c FROM oauth_tokens').get() as { c: number }).c, 3);
  assert.equal((await callMcp('/mcp', tok0.access_token)).status, 200, 'A0 stays valid during 60s overlap');
  assert.equal((await callMcp('/mcp/', tok1.access_token)).status, 200, 'A1 works on /mcp/');

  // 8. Concurrent duplicate refresh retries of R0 inside 30s grace return IDENTICAL (A1, R1) with zero DB churn.
  clockMs += 5_000;
  const basicAuth = 'Basic ' + Buffer.from(`${encodeURIComponent(reg.client_id)}:${encodeURIComponent(reg.client_secret)}`).toString('base64');
  const [gA, gB] = await Promise.all([
    callOAuth('/oauth/token', form({ grant_type: 'refresh_token', refresh_token: tok0.refresh_token, client_id: reg.client_id, client_secret: reg.client_secret })),
    callOAuth('/oauth/token', form({ grant_type: 'refresh_token', refresh_token: tok0.refresh_token }, { authorization: basicAuth })),
  ]);
  assert.equal(gA.status, 200);
  assert.equal(gB.status, 200);
  const gAJson = (await gA.json()) as { access_token: string; refresh_token: string };
  const gBJson = (await gB.json()) as { access_token: string; refresh_token: string };
  assert.deepEqual(gAJson, tok1);
  assert.deepEqual(gBJson, tok1);
  assert.equal((db.prepare('SELECT COUNT(*) AS c FROM oauth_tokens').get() as { c: number }).c, 3);

  // 9. Past 60s overlap, A0 returns 401 invalid_token; A1 still succeeds.
  clockMs += 56_000;
  const a0Expired = await callMcp('/mcp', tok0.access_token);
  assert.equal(a0Expired.status, 401);
  assert.match(a0Expired.headers.get('www-authenticate') ?? '', /error="invalid_token"/);
  assert.equal((await callMcp('/mcp', tok1.access_token)).status, 200);

  // 10. Replay of R0 past 30s grace window revokes the ENTIRE grant immediately!
  const replay = await callOAuth(
    '/oauth/token',
    form({
      grant_type: 'refresh_token',
      refresh_token: tok0.refresh_token,
      client_id: reg.client_id,
      client_secret: reg.client_secret,
    }),
  );
  assert.equal(replay.status, 400);
  assert.equal((db.prepare('SELECT COUNT(*) AS c FROM oauth_tokens').get() as { c: number }).c, 0);
  assert.equal((await callMcp('/mcp', tok1.access_token)).status, 401);

  // 11. Revoking the prior access token A2_0 during the 60s overlap window revokes the ENTIRE grant (A2_0, A2_1, R2_1).
  const page2 = await callOAuth(
    `/oauth/authorize?response_type=code&client_id=${reg.client_id}&redirect_uri=${encodeURIComponent(redir)}&code_challenge=${challenge}&code_challenge_method=S256&scope=crawl:read%20crawl:fetch&resource=${encodeURIComponent(origin + '/mcp/')}`,
    { headers: { cookie: `${ADMIN_COOKIE_NAME}=${adm.value}` } },
  );
  assert.equal(page2.status, 200);
  const html2 = await page2.text();
  const sealed2 = /name="sealed" value="([^"]+)"/.exec(html2)![1]!;
  const csrf2 = /name="csrf" value="([^"]+)"/.exec(html2)![1]!;
  const approve2 = await callOAuth(
    '/oauth/authorize',
    form({ sealed: sealed2, csrf: csrf2, decision: 'approve', owner_token: OWNER }, { cookie: `__Host-ef_oauth_csrf=${csrf2}` }),
  );
  assert.equal(approve2.status, 302);
  const code2 = new URL(approve2.headers.get('location')!).searchParams.get('code')!;
  const ex2 = await callOAuth(
    '/oauth/token',
    form({
      grant_type: 'authorization_code',
      code: code2,
      code_verifier: verifier,
      client_id: reg.client_id,
      client_secret: reg.client_secret,
      redirect_uri: redir,
    }),
  );
  assert.equal(ex2.status, 200);
  const tok2_0 = (await ex2.json()) as { access_token: string; refresh_token: string };
  clockMs += 55 * 60_000;
  const r2_1Res = await callOAuth(
    '/oauth/token',
    form({
      grant_type: 'refresh_token',
      refresh_token: tok2_0.refresh_token,
      client_id: reg.client_id,
      client_secret: reg.client_secret,
    }),
  );
  assert.equal(r2_1Res.status, 200);
  const tok2_1 = (await r2_1Res.json()) as { access_token: string; refresh_token: string };
  assert.equal((await callMcp('/mcp', tok2_0.access_token)).status, 200, 'A2_0 valid during overlap before revoke');
  assert.equal((await callMcp('/mcp', tok2_1.access_token)).status, 200, 'A2_1 valid before revoke');

  // 11a. Omitted client_id cannot revoke a confidential client's token (401); unrelated client_id is a 200 no-op.
  const anonRev = await callOAuth('/oauth/revoke', form({ token: tok2_0.access_token }));
  assert.equal(anonRev.status, 401, 'omitted client_id must be rejected for confidential client token');
  const crossRev = await callOAuth('/oauth/revoke', form({ token: tok2_0.access_token, client_id: 'mcp_other_public' }));
  assert.equal(crossRev.status, 200, 'cross-client revoke returns 200 no-op per RFC 7009');
  assert.equal((await callMcp('/mcp', tok2_1.access_token)).status, 200, 'grant remains alive after rejected/cross-client revokes');

  // 11b. Confidential 30s grace replay succeeds even when the per-grant refresh rate limit is at MaxRotations (6).
  const grantRow = db.prepare(`SELECT grant_id FROM oauth_tokens WHERE kind = 'refresh' LIMIT 1`).get() as { grant_id: string };
  db.prepare(`INSERT OR REPLACE INTO oauth_grant_rate_limits (grant_id, count, reset_at) VALUES (?, 6, ?)`).run(
    grantRow.grant_id,
    clockMs + 60_000,
  );
  const graceAtMax = await callOAuth(
    '/oauth/token',
    form({
      grant_type: 'refresh_token',
      refresh_token: tok2_0.refresh_token,
      client_id: reg.client_id,
      client_secret: reg.client_secret,
    }),
  );
  assert.equal(graceAtMax.status, 200, 'confidential 30s grace replay must not 429 at MaxRotations');
  assert.deepEqual(await graceAtMax.json(), tok2_1);

  const revOverlap = await callOAuth(
    '/oauth/revoke',
    form({
      token: tok2_0.access_token,
      client_id: reg.client_id,
      client_secret: reg.client_secret,
    }),
  );
  assert.equal(revOverlap.status, 200);
  assert.equal((db.prepare('SELECT COUNT(*) AS c FROM oauth_tokens').get() as { c: number }).c, 0);
  assert.equal((await callMcp('/mcp', tok2_0.access_token)).status, 401);
  assert.equal((await callMcp('/mcp', tok2_1.access_token)).status, 401);

  // 12. Public DCR ("none") still succeeds cleanly without minting or storing a client_secret (even if client_name mentions client_secret_post).
  const pubRegRes = await callOAuth('/oauth/register', {
    method: 'POST',
    headers: { 'cf-connecting-ip': '198.51.100.78' },
    body: JSON.stringify({
      client_name: 'PublicPKCE client_secret_post',
      token_endpoint_auth_method: 'none',
      redirect_uris: ['http://127.0.0.1:4321/cb'],
    }),
  });
  assert.equal(pubRegRes.status, 201);
  const pubReg = (await pubRegRes.json()) as { client_id: string; client_secret?: string };
  assert.equal(pubReg.client_secret, undefined);
  assert.equal((await store.getClient(pubReg.client_id))?.clientSecretHash, undefined);

  // 13. Escaped JSON Unicode in token_endpoint_auth_method ("client_secret\u005fpost") still mints and stores a client_secret.
  const escRegRes = await callOAuth('/oauth/register', {
    method: 'POST',
    headers: { 'cf-connecting-ip': '198.51.100.79' },
    body: '{"client_name":"EscapedConf","token_endpoint_auth_method":"client_secret\\u005fpost","redirect_uris":["http://127.0.0.1:4321/cb"]}',
  });
  assert.equal(escRegRes.status, 201);
  const escReg = (await escRegRes.json()) as { client_id: string; client_secret?: string; token_endpoint_auth_method: string };
  assert.equal(escReg.token_endpoint_auth_method, 'client_secret_post');
  assert.ok(escReg.client_secret?.startsWith('efs_'), 'escaped client_secret_post must mint efs_ secret');
  assert.ok((await store.getClient(escReg.client_id))?.clientSecretHash, 'escaped client_secret_post must persist clientSecretHash');
  } finally {
    Date.now = origDateNow;
  }
});
