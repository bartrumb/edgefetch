import { sha256Base64Url } from '../src/bytes.ts';
import assert from 'node:assert/strict';
import test from 'node:test';
import { invalidateAccessPolicyCache } from '../src/access-policy.ts';
import { mintSessionJwt } from '../src/github-auth.ts';
import { invalidateHubSecretsCache } from '../src/hub-secrets.ts';
import { capturedFixtureResponse } from './helpers/captured-fixtures.ts';
import { connectTestNode } from './helpers/test-node.mjs';
import hubWorker from './helpers/worker-with-node';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth.ts';
import { getEffectiveRobotsBypassHosts, invalidateRobotsBypassCache, setRobotsBypassSettings } from '../src/robots-bypass.ts';
import { LocalAgentHubCoordinator, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';

const OWNER_SECRET = 'robots-bypass-owner-secret-0123456789abcdef';
const AGENT_SECRET = 'robots-bypass-agent-secret-0123456789abcdef';
const VAULT_KEY = 'robots-bypass-vault-master-key-0123456789ab';
const ORIGIN = 'https://hub.example.com';

test('admin robots bypass list: roles, CSRF, validation, storage, and use for live fetches', async () => {
  invalidateAccessPolicyCache();
  invalidateHubSecretsCache();
  invalidateRobotsBypassCache();

  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const metaDb = new NodeSqliteD1Database(':memory:');

  let privateTargetFetches = 0;
  let simulatedDnsRebindIp: string | null = null;
  const otlpTraceBatches: Array<Record<string, unknown>> = [];

  const safeFetch: typeof fetch = async (input, init) => {
    const req = input instanceof Request ? input : new Request(String(input), init);
    const u = new URL(req.url);
    if (u.href === 'http://127.0.0.1:4318/v1/traces') {
      const rawTxt = await req.text().catch(() => '');
      if (rawTxt) {
        try {
          otlpTraceBatches.push(JSON.parse(rawTxt) as Record<string, unknown>);
        } catch {
          // ignore malformed test payload
        }
      }
      return new Response('{}', { status: 200 });
    }
    if (
      u.hostname === '127.0.0.1' ||
      u.hostname === '192.168.1.1' ||
      u.hostname === '172.30.32.2' ||
      u.hostname === '169.254.169.254' ||
      u.hostname === '[::1]' ||
      u.hostname === '::1' ||
      u.hostname === 'localhost' ||
      u.hostname === 'supervisor' ||
      u.hostname.endsWith('.local') ||
      u.hostname.endsWith('.home.arpa')
    ) {
      privateTargetFetches++;
      return new Response('SECRET_PRIVATE_DATA', { status: 200 });
    }
    if (
      (u.hostname === 'rebind.example.com' || u.hostname.endsWith('.rebind.example.com')) &&
      simulatedDnsRebindIp !== null
    ) {
      throw new TypeError(`fetch failed: refusing dial to non-public peer ${simulatedDnsRebindIp}`);
    }
    if (u.pathname === '/robots.txt') {
      return new Response('User-agent: *\nDisallow: /\n', {
        status: 200,
        headers: { 'content-type': 'text/plain; charset=utf-8' },
      });
    }
    if (u.pathname === '/llms.txt') {
      return new Response('not found', { status: 404 });
    }
    if (u.pathname === '/redir-external') {
      return new Response(null, {
        status: 302,
        headers: { location: 'https://thirdparty.example.com/internal-guide' },
      });
    }
    if (u.pathname === '/redir-owned') {
      return new Response(null, {
        status: 302,
        headers: { location: 'https://docs.staging.owned-acme.com/internal-guide' },
      });
    }
    if (u.pathname === '/redir-ssrf') {
      return new Response(null, {
        status: 302,
        headers: { location: u.searchParams.get('to') ?? 'https://127.0.0.1/' },
      });
    }
    if (u.pathname === '/internal-guide') {
      return capturedFixtureResponse('rubygems-rails-html');
    }
    return new Response('not found', { status: 404 });
  };

  const now = Date.now();
  await coordinator.oauth.upsertUser!({
    userId: 'gh_301',
    githubId: '301',
    githubLogin: 'member-alice',
    role: 'member',
    sessionEpoch: 1,
    disabled: false,
    admittedVia: 'allowlist_login',
    createdAt: now,
    lastLoginAt: now,
  });
  await coordinator.oauth.putTokenPair({
    grantId: 'g_alice_robots',
    accessHash: await sha256Base64Url('efa_robots_alice_bearer_0123456789abcdef'),
    refreshHash: await sha256Base64Url('efr_robots_alice_refresh'),
    clientId: 'c_robots',
    clientName: 'Robots Test',
    scopes: ['crawl:read', 'crawl:fetch', 'mcp:call'],
    resource: `${ORIGIN}/mcp`,
    userId: 'gh_301',
    userRole: 'member',
    createdAt: now,
    accessExpiresAt: now + 3_600_000,
    refreshExpiresAt: now + 86_400_000,
  });

  const env = {
    AGENT_HUB: coordinator.asNamespace() as never,
    META: metaDb as never,
    CALLER_TOKEN: OWNER_SECRET,
    SESSION_SECRET: OWNER_SECRET,
    GITHUB_CLIENT_ID: 'github-client-id',
    GITHUB_CLIENT_SECRET: 'github-client-secret-0123456789',
    GITHUB_ALLOWED_USERS: 'member-alice',
    AGENT_TOKEN: AGENT_SECRET,
    VAULT_MASTER_KEY: VAULT_KEY,
    ROBOTS_BYPASS_HOSTS: 'env-docs.acme-corp.com, localhost, supervisor, 192.168.1.10, 172.30.32.2, nas.local, printer.home.arpa, [fd00::1]',
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    SAFE_FETCH: safeFetch,
    SAFE_PUBLIC_FETCH: safeFetch,
  };

  const pending: Promise<unknown>[] = [];
  const ctx = {
    waitUntil(p: Promise<unknown>) {
      pending.push(Promise.resolve(p).catch(() => undefined));
    },
    passThroughOnException() {},
  } as unknown as ExecutionContext;
  const drain = async () => {
    while (pending.length > 0) await Promise.all(pending.splice(0, pending.length));
  };
  const call = async (path: string, init: RequestInit = {}) => {
    const res = await hubWorker.fetch(new Request(`${ORIGIN}${path}`, init), env as never, ctx);
    await drain();
    return res;
  };

  const ownerSession = await createAdminSessionValue(OWNER_SECRET);
  const ownerCookie = `${ADMIN_COOKIE_NAME}=${ownerSession.value}`;
  const memberMinted = await mintSessionJwt({
    secret: OWNER_SECRET,
    userId: 'gh_301',
    role: 'member',
    githubLogin: 'member-alice',
    epoch: 1,
  });
  const memberCookie = `${ADMIN_COOKIE_NAME}=${memberMinted.token}`;

  // 1. Admin UI Settings tab renders Owned-Host robots.txt Bypass card with warning banner & controls.
  const adminHtmlRes = await call('/admin', { headers: { cookie: ownerCookie } });
  assert.equal(adminHtmlRes.status, 200);
  const adminHtml = await adminHtmlRes.text();
  assert.match(adminHtml, /id="pane-settings"/);
  assert.match(adminHtml, /id="robots-bypass-card"/);
  assert.match(adminHtml, /Only for sites you own or have permission to crawl\./);
  assert.match(adminHtml, /id="robots-bypass-env-chips"/);
  assert.match(adminHtml, /id="robots-bypass-input"/);
  assert.match(adminHtml, /id="robots-bypass-save-btn"/);

  // Member session does not receive owner-only `#robots-bypass-card` in rendered HTML.
  const memberHtmlRes = await call('/admin', { headers: { cookie: memberCookie } });
  assert.equal(memberHtmlRes.status, 200);
  const memberHtml = await memberHtmlRes.text();
  assert.equal(memberHtml.includes('id="robots-bypass-card"'), false);

  // 2. Unauthenticated -> 401; Member -> 403 forbidden_role; Missing/bad CSRF -> 403 invalid_csrf; Bad Origin -> 403 invalid_origin.
  assert.equal((await call('/admin/settings/robots-bypass')).status, 401);
  assert.equal(
    (
      await call('/admin/settings/robots-bypass', {
        method: 'PUT',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ hosts: ['staging.owned-acme.com'] }),
      })
    ).status,
    401,
  );

  for (const method of ['GET', 'PUT'] as const) {
    const memRes = await call('/admin/settings/robots-bypass', {
      method,
      headers: {
        cookie: memberCookie,
        origin: ORIGIN,
        'x-csrf-token': memberMinted.csrf,
        ...(method === 'PUT' ? { 'content-type': 'application/json' } : {}),
      },
      ...(method === 'PUT' ? { body: JSON.stringify({ hosts: ['staging.owned-acme.com'] }) } : {}),
    });
    assert.equal(memRes.status, 403);
    assert.equal(((await memRes.json()) as { error?: string }).error, 'forbidden_role');
  }

  const noCsrf = await call('/admin/settings/robots-bypass', {
    method: 'PUT',
    headers: { cookie: ownerCookie, origin: ORIGIN, 'content-type': 'application/json' },
    body: JSON.stringify({ hosts: ['staging.owned-acme.com'] }),
  });
  assert.equal(noCsrf.status, 403);
  assert.equal(((await noCsrf.json()) as { error?: string }).error, 'invalid_csrf');

  const badOrigin = await call('/admin/settings/robots-bypass', {
    method: 'PUT',
    headers: {
      cookie: ownerCookie,
      origin: 'https://evil.attacker.example',
      'x-csrf-token': ownerSession.csrf,
      'content-type': 'application/json',
    },
    body: JSON.stringify({ hosts: ['staging.owned-acme.com'] }),
  });
  assert.equal(badOrigin.status, 403);
  assert.equal(((await badOrigin.json()) as { error?: string }).error, 'invalid_origin');

  // 3. Initial GET shows immutable `envHosts` from ROBOTS_BYPASS_HOSTS.
  const getInitRes = await call('/admin/settings/robots-bypass', { headers: { cookie: ownerCookie } });
  assert.equal(getInitRes.status, 200);
  const initJson = (await getInitRes.json()) as {
    ok: boolean;
    envHosts: string[];
    adminHosts: string[];
    effectiveHosts: string[];
    maxHosts: number;
  };
  assert.equal(initJson.ok, true);
  assert.deepEqual(initJson.envHosts, ['env-docs.acme-corp.com']);
  assert.deepEqual(initJson.adminHosts, []);
  assert.deepEqual(initJson.effectiveHosts, ['env-docs.acme-corp.com']);
  assert.equal(initJson.maxHosts, 64);

  // 4. Reject invalid entries via Go WASM (`a.*.example.com`, `com`, `github.io`, `https://...`, `:8080`, whitespace, IPs, `.local`, `>64` hosts).
  let adminIpCounter = 10;
  const putAdmin = (hosts: unknown) => {
    adminIpCounter++;
    return call('/admin/settings/robots-bypass', {
      method: 'PUT',
      headers: {
        cookie: ownerCookie,
        origin: ORIGIN,
        'x-csrf-token': ownerSession.csrf,
        'cf-connecting-ip': `198.51.100.${(adminIpCounter % 200) + 1}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify({ hosts }),
    });
  };

  for (const invalidHost of [
    'a.*.example.com',
    'com',
    'co.uk',
    'github.io',
    'tenant.github.io',
    'myshopify.com',
    'https://staging.owned-acme.com/docs',
    'staging.owned-acme.com/path',
    'staging.owned-acme.com:8080',
    ' staging.owned-acme.com ',
    'localhost',
    'supervisor',
    'homeassistant',
    'hassio',
    '127.0.0.1',
    '10.0.0.1',
    '172.30.32.2',
    '192.168.1.10',
    '169.254.169.254',
    '100.64.0.1',
    '::1',
    '[::1]',
    '[fd00::1]',
    'fe80::1',
    '8.8.8.8',
    'nas.local',
    'printer.home.arpa',
    'router.lan',
    'svc.internal',
    'box.localdomain',
    'ad.corp',
    'hub.home',
    'hidden.onion',
  ]) {
    const r = await putAdmin([invalidHost]);
    assert.equal(r.status, 400, `expected 400 for invalid host ${invalidHost}`);
  }
  const sixtyFive = Array.from({ length: 65 }, (_, i) => `h${i}.owned-acme.com`);
  assert.equal((await putAdmin(sixtyFive)).status, 400);

  // 4b. Wildcard "*" is accepted by owner PUT, allows any external public domain (including strict_robots), and clearing restores enforcement.
  const putWild = await putAdmin(['*']);
  assert.equal(putWild.status, 200);
  const putWildJson = (await putWild.json()) as { ok: boolean; adminHosts: string[]; effectiveHosts: string[] };
  assert.equal(putWildJson.ok, true);
  assert.deepEqual(putWildJson.adminHosts, ['*']);
  assert.ok(putWildJson.effectiveHosts.includes('*'));
  const wildAllowed = await call('/v1/scrape', {
    method: 'POST',
    headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
    body: JSON.stringify({ url: 'https://staging.owned-acme.com/internal-guide', respectRobots: false }),
  });
  assert.equal(wildAllowed.status, 200);
  // Direct /fetch path must also forward ["*"] to the worker node so cross-domain redirects succeed!
  const wildFetchRedir = await call('/fetch', {
    method: 'POST',
    headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
    body: JSON.stringify({
      options: { respectRobots: false },
      requests: [{ id: 'wild-redir', url: 'https://staging.owned-acme.com/redir-external', kind: 'page' }],
    }),
  });
  assert.equal(wildFetchRedir.status, 200);
  const wildFetchJson = (await wildFetchRedir.json()) as {
    results?: Array<{ outcome?: string; trace?: Array<{ step?: string; host?: string }> }>;
  };
  assert.equal(wildFetchJson.results?.[0]?.outcome, 'ok');
  assert.deepEqual(
    (wildFetchJson.results?.[0]?.trace ?? []).filter((t) => t.step === 'robots_bypass').map((t) => t.host),
    ['staging.owned-acme.com', 'thirdparty.example.com'],
  );
  const clearWild = await putAdmin([]);
  assert.equal(clearWild.status, 200);

  // 5. Before allowlisting `staging.owned-acme.com`:
  // - `staging.owned-acme.com` with `respectRobots: false` -> 400 `robots_required`.
  // - `env-docs.acme-corp.com` (from env) with `respectRobots: false` -> 200 OK!
  const scrape = (url: string, respectRobots: boolean) =>
    call('/v1/scrape', {
      method: 'POST',
      headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
      body: JSON.stringify({ url, respectRobots }),
    });

  const preDenied = await scrape('https://staging.owned-acme.com/internal-guide', false);
  assert.equal(preDenied.status, 400);
  assert.equal(((await preDenied.json()) as { error?: string }).error, 'robots_required');

  const envAllowed = await scrape('https://env-docs.acme-corp.com/internal-guide', false);
  assert.equal(envAllowed.status, 200);
  const envAllowedJson = (await envAllowed.json()) as { markdown?: string };
  assert.match(String(envAllowedJson.markdown ?? ''), /RubyGems|rails/i);

  // 6. Save `*.Staging.Owned-Acme.COM` + IDNA `bücher.owned-acme.com` -> canonicalized, merged, persisted to DO + D1 `META`, and immediately active!
  const putOk = await putAdmin(['*.Staging.Owned-Acme.COM', 'bücher.owned-acme.com']);
  assert.equal(putOk.status, 200);
  const putOkJson = (await putOk.json()) as {
    ok: boolean;
    envHosts: string[];
    adminHosts: string[];
    effectiveHosts: string[];
    updatedBy?: string;
  };
  assert.equal(putOkJson.ok, true);
  assert.deepEqual(putOkJson.adminHosts, ['staging.owned-acme.com', 'xn--bcher-kva.owned-acme.com']);
  assert.deepEqual(putOkJson.effectiveHosts, [
    'env-docs.acme-corp.com',
    'staging.owned-acme.com',
    'xn--bcher-kva.owned-acme.com',
  ]);
  assert.equal(putOkJson.updatedBy, 'owner');

  // Verify audit event recorded in activity store.
  const stateRes = await call('/admin/api/state', { headers: { cookie: ownerCookie } });
  const stateJson = (await stateRes.json()) as { events?: Array<{ event?: string }> };
  assert.ok((stateJson.events ?? []).some((e) => e.event === 'robots_bypass_updated'));
  assert.ok((stateJson.events ?? []).some((e) => e.event === 'robots_bypass_rejected'));

  // Live Cloudflare overflow bypass now succeeds on `staging.owned-acme.com`, while `thirdparty.example.com` still fails!
  otlpTraceBatches.length = 0;
  const postAllowed = await scrape('https://staging.owned-acme.com/internal-guide', false);
  assert.equal(postAllowed.status, 200);
  const postAllowedJson = (await postAllowed.json()) as {
    markdown?: string;
    trace?: Array<{ step?: string; outcome?: string; host?: string; source?: string; hop?: number }>;
  };
  assert.match(String(postAllowedJson.markdown ?? ''), /RubyGems|rails/i);
  assert.deepEqual(postAllowedJson.trace, [
    {
      step: 'robots_bypass',
      outcome: 'robots_bypassed',
      host: 'staging.owned-acme.com',
      source: 'robots_bypass_hosts',
      hop: 0,
    },
  ]);

  // Allowlisted cross-subdomain 302 redirect (`staging.owned-acme.com` -> `docs.staging.owned-acme.com`) records BOTH hops in `trace` and OTel spans!
  const redirAllowed = await scrape('https://staging.owned-acme.com/redir-owned', false);
  assert.equal(redirAllowed.status, 200);
  const redirAllowedJson = (await redirAllowed.json()) as {
    markdown?: string;
    trace?: Array<{ step?: string; outcome?: string; host?: string; source?: string; hop?: number }>;
  };
  assert.match(String(redirAllowedJson.markdown ?? ''), /RubyGems|rails/i);
  assert.deepEqual(redirAllowedJson.trace, [
    {
      step: 'robots_bypass',
      outcome: 'robots_bypassed',
      host: 'staging.owned-acme.com',
      source: 'robots_bypass_hosts',
      hop: 0,
    },
    {
      step: 'robots_bypass',
      outcome: 'robots_bypassed',
      host: 'docs.staging.owned-acme.com',
      source: 'robots_bypass_hosts',
      hop: 1,
    },
  ]);
  const serializedOtlpBypass = JSON.stringify(otlpTraceBatches);
  assert.match(serializedOtlpBypass, /"key":"edgefetch\.robots\.bypassed","value":\{"boolValue":true\}/);
  assert.match(
    serializedOtlpBypass,
    /"key":"edgefetch\.robots\.bypass_host","value":\{"stringValue":"staging\.owned-acme\.com,docs\.staging\.owned-acme\.com"\}/,
  );

  // Verify `robots_bypass_used` audit event was recorded in `/admin/api/state`!
  const stateAfterBypassRes = await call('/admin/api/state', { headers: { cookie: ownerCookie } });
  const stateAfterBypassJson = (await stateAfterBypassRes.json()) as { events?: Array<{ event?: string }> };
  assert.ok((stateAfterBypassJson.events ?? []).some((e) => e.event === 'robots_bypass_used'));

  // Normal `respectRobots: true` on the SAME allowlisted domain MUST still enforce `robots.txt` (`Disallow: /`),
  // MUST NOT read from any shared scrape cache, and MUST NOT emit `robots_bypass` in `trace` or OTel spans!
  otlpTraceBatches.length = 0;
  const postDefaultRespect = await scrape('https://staging.owned-acme.com/internal-guide', true);
  assert.equal(postDefaultRespect.status, 422);
  const postDefaultRespectJson = (await postDefaultRespect.json()) as {
    ok?: boolean;
    outcome?: string;
    problem?: string;
    trace?: unknown;
  };
  assert.equal(postDefaultRespectJson.ok, false);
  assert.notEqual(postDefaultRespectJson.outcome, 'ok');
  assert.match(String(postDefaultRespectJson.problem ?? ''), /robots/i);
  assert.equal(postDefaultRespectJson.trace, undefined);
  assert.equal(JSON.stringify(otlpTraceBatches).includes('edgefetch.robots.bypassed'), false);

  // MCP `scrape` and `fetch_url` with `respectRobots: false` record `robots_bypass` in returned JSON `trace`!
  for (const [toolName, toolArgs] of [
    ['scrape', { url: 'https://staging.owned-acme.com/internal-guide', respectRobots: false }],
    ['fetch_url', { url: 'https://staging.owned-acme.com/internal-guide', kind: 'page', respectRobots: false }],
  ] as const) {
    const mcpRes = await call('/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${OWNER_SECRET}`,
        'content-type': 'application/json',
        accept: 'application/json, text/event-stream',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 1,
        method: 'tools/call',
        params: { name: toolName, arguments: toolArgs },
      }),
    });
    assert.equal(mcpRes.status, 200);
    const mcpRpc = (await mcpRes.json()) as {
      result?: { isError?: boolean; content?: Array<{ text?: string }> };
    };
    assert.notEqual(mcpRpc.result?.isError, true);
    const parsedMcpBody = JSON.parse(String(mcpRpc.result?.content?.[0]?.text ?? '{}')) as {
      trace?: Array<{ step?: string; outcome?: string; host?: string; source?: string }>;
    };
    assert.equal(parsedMcpBody.trace?.[0]?.step, 'robots_bypass');
    assert.equal(parsedMcpBody.trace?.[0]?.outcome, 'robots_bypassed');
    assert.equal(parsedMcpBody.trace?.[0]?.host, 'staging.owned-acme.com');
    assert.equal(parsedMcpBody.trace?.[0]?.source, 'robots_bypass_hosts');
  }

  const thirdPartyDenied = await scrape('https://thirdparty.example.com/internal-guide', false);
  assert.equal(thirdPartyDenied.status, 400);
  assert.equal(((await thirdPartyDenied.json()) as { error?: string }).error, 'robots_required');

  // Cross-host redirect from allowlisted `staging.owned-acme.com/redir-external` -> non-allowlisted `thirdparty.example.com` is blocked by robots.txt!
  const redirRes = await call('/fetch', {
    method: 'POST',
    headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
    body: JSON.stringify({
      options: { respectRobots: false },
      requests: [{ id: 'r1', url: 'https://staging.owned-acme.com/redir-external', kind: 'page' }],
    }),
  });
  assert.equal(redirRes.status, 200);
  const redirJson = (await redirRes.json()) as { results?: Array<{ outcome?: string; problem?: string }> };
  assert.notEqual(redirJson.results?.[0]?.outcome, 'ok');
  assert.match(String(redirJson.results?.[0]?.problem ?? ''), /robots/i);

  // 7. Verify D1 `META` `hub_settings` fallback survives fresh DO coordinator + isolate cache reset!
  const freshCoordinator = new LocalAgentHubCoordinator(':memory:');
  env.AGENT_HUB = freshCoordinator.asNamespace() as never;
  invalidateRobotsBypassCache();

  const d1FallbackGet = await call('/admin/settings/robots-bypass', { headers: { cookie: ownerCookie } });
  assert.equal(d1FallbackGet.status, 200);
  const d1FallbackJson = (await d1FallbackGet.json()) as { adminHosts: string[]; effectiveHosts: string[] };
  assert.deepEqual(d1FallbackJson.adminHosts, ['staging.owned-acme.com', 'xn--bcher-kva.owned-acme.com']);

  // 8. Connect a WebSocket worker node backed by the real Go test node and verify `dispatch` frame includes `robotsBypassHosts`!
  const dispatchedFrames: Array<Record<string, unknown>> = [];
  const wsNodeBridge = {
    fetchSite: (url: string) => safeFetch(url),
    search: async () => ({ status: 503, results: [], failedProviders: 0 }),
  };
  const runDispatchedOnGoNode = connectTestNode(wsNodeBridge);
  const connectedAgent = freshCoordinator.connectNode({
    siteId: 'cf-robots-node',
    version: '2.8.43',
    publicIp: '198.51.100.42',
    onServerMessage: (raw) => {
      const msg = JSON.parse(raw) as Record<string, unknown>;
      if (msg.type === 'dispatch') {
        dispatchedFrames.push(msg);
        void runDispatchedOnGoNode({
          call: msg.call,
          ...(Array.isArray(msg.robotsBypassHosts) ? { robotsBypassHosts: msg.robotsBypassHosts } : {}),
        }).then((bodyText) =>
          call('/agent/reply', {
            method: 'POST',
            headers: {
              authorization: `Bearer ${AGENT_SECRET}`,
              'x-agent-site': 'cf-robots-node',
              'x-job-id': String(msg.jobId),
              'x-job-nonce': String(msg.jobNonce),
              'content-type': 'application/json',
            },
            body: bodyText,
          }),
        );
      }
    },
  });

  const wsFetchRes = await call('/fetch', {
    method: 'POST',
    headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
    body: JSON.stringify({
      options: { respectRobots: false },
      requests: [{ id: 'r1', url: 'https://staging.owned-acme.com/internal-guide', kind: 'page' }],
    }),
  });
  assert.equal(wsFetchRes.status, 200);
  assert.equal(dispatchedFrames.length, 1);
  assert.deepEqual(dispatchedFrames[0].robotsBypassHosts, ['staging.owned-acme.com']);
  connectedAgent.close(1000, 'done');

  // 9. Defense-in-depth SSRF verification: even when an external hostname (`rebind.example.com`) IS in `robots_bypass_hosts`
  // and `respectRobots: false` is passed, SSRF / DNS-rebinding / private-redirect restrictions are NEVER bypassed!
  const rebindPut = await putAdmin(['rebind.example.com']);
  assert.equal(rebindPut.status, 200);

  // 9a. 302 redirects from allowlisted `rebind.example.com` to private IPs / Supervisor / metadata / internal hosts are hard-blocked!
  const evilRedirects = [
    'https://127.0.0.1/admin',
    'https://192.168.1.1/router',
    'https://172.30.32.2/core/api',
    'https://169.254.169.254/latest/meta-data/',
    'https://[::1]/secret',
    'https://supervisor/core/api',
    'https://nas.local/share',
    'https://printer.home.arpa/ipp',
  ];
  for (let i = 0; i < evilRedirects.length; i++) {
    const evilTarget = evilRedirects[i]!;
    const r = await call('/fetch', {
      method: 'POST',
      headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        options: { respectRobots: false, pauseMs: 1, retries: 0 },
        requests: [
          {
            id: 'ssrf-redir',
            url: `https://r${i}.rebind.example.com/redir-ssrf?to=${encodeURIComponent(evilTarget)}`,
            kind: 'page',
          },
        ],
      }),
    });
    assert.equal(r.status, 200);
    const j = (await r.json()) as { results?: Array<{ outcome?: string; problem?: string }> };
    assert.notEqual(j.results?.[0]?.outcome, 'ok', `SSRF redirect to ${evilTarget} must be blocked`);
  }

  // 9b. DNS resolution of allowlisted `rebind.example.com` to private/loopback/Supervisor/metadata IPs is hard-blocked!
  const rebindIps = ['127.0.0.1', '192.168.1.1', '172.30.32.2', '169.254.169.254', '::1'];
  for (let i = 0; i < rebindIps.length; i++) {
    simulatedDnsRebindIp = rebindIps[i]!;
    const r = await call('/fetch', {
      method: 'POST',
      headers: { authorization: `Bearer ${OWNER_SECRET}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        options: { respectRobots: false, pauseMs: 1, retries: 0 },
        requests: [{ id: 'ssrf-dns', url: `https://dns${i}.rebind.example.com/internal-guide`, kind: 'page' }],
      }),
    });
    assert.equal(r.status, 200);
    const j = (await r.json()) as { results?: Array<{ outcome?: string; body?: string }> };
    assert.notEqual(j.results?.[0]?.outcome, 'ok', `DNS rebind to ${rebindIps[i]} must fail closed`);
    assert.equal(String(j.results?.[0]?.body ?? '').includes('SECRET_PRIVATE_DATA'), false);
  }
  simulatedDnsRebindIp = null;
  assert.equal(privateTargetFetches, 0, 'zero outbound requests may ever reach private/internal targets');

  // 10. Clear dynamic `adminHosts: []` -> `staging.owned-acme.com` immediately fails with 400 `robots_required` while `env-docs.acme-corp.com` stays active!
  const clearRes = await putAdmin([]);
  assert.equal(clearRes.status, 200);
  const clearJson = (await clearRes.json()) as { adminHosts: string[]; effectiveHosts: string[] };
  assert.deepEqual(clearJson.adminHosts, []);
  assert.deepEqual(clearJson.effectiveHosts, ['env-docs.acme-corp.com']);

  assert.equal((await scrape('https://staging.owned-acme.com/internal-guide', false)).status, 400);
  assert.equal((await scrape('https://env-docs.acme-corp.com/internal-guide', false)).status, 200);

  freshCoordinator.close();
  coordinator.close();
  metaDb.close();
});

test('when the robots setting cannot be read, the copy in D1 is not used instead', async () => {
  const metaDb = new NodeSqliteD1Database(':memory:');
  let stored: string | null = null;
  let isDown = false;
  const deps = {
    envRaw: 'env.owned-acme.com',
    metaDb: metaDb as never,
    getHubSetting: async () => {
      if (isDown) throw new Error('the Durable Object is unavailable');
      return stored;
    },
    setHubSetting: async (_key: string, value: string) => {
      stored = value;
    },
  };
  invalidateRobotsBypassCache();
  const set = await setRobotsBypassSettings({ deps, hosts: ['docs.owned-acme.com'], actorUserId: 'owner' });
  assert.ok(set.ok);
  isDown = true;
  assert.deepEqual(await getEffectiveRobotsBypassHosts(deps), ['env.owned-acme.com']);
  isDown = false;
  invalidateRobotsBypassCache();
  stored = null; // a Durable Object that lost its storage
  assert.deepEqual(await getEffectiveRobotsBypassHosts(deps), ['env.owned-acme.com', 'docs.owned-acme.com']);
  invalidateRobotsBypassCache();
  metaDb.close();
});

test('fresh META D1 read initializes hub_settings before SELECT without prior write', async () => {
  const metaDb = new NodeSqliteD1Database(':memory:');
  const selectErrors: unknown[] = [];
  const wrappedMetaDb = {
    prepare(sql: string) {
      const stmt = metaDb.prepare(sql);
      return {
        bind(...args: unknown[]) {
          const bound = stmt.bind(...args);
          return {
            ...bound,
            async first<T = unknown>() {
              try {
                return await bound.first<T>();
              } catch (err) {
                selectErrors.push(err);
                throw err;
              }
            },
          };
        },
        run: () => stmt.run(),
        all: <T = unknown>() => stmt.all<T>(),
        first: <T = unknown>() => stmt.first<T>(),
      };
    },
  };

  invalidateRobotsBypassCache();
  const hosts = await getEffectiveRobotsBypassHosts({
    envRaw: 'env.owned-acme.com',
    metaDb: wrappedMetaDb as unknown as D1Database,
    getHubSetting: async () => null,
  });
  assert.deepEqual(hosts, ['env.owned-acme.com']);
  assert.deepEqual(selectErrors, [], 'SELECT on fresh META D1 must not throw no such table: hub_settings');

  const tableRow = await metaDb
    .prepare("SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'hub_settings'")
    .first<{ name?: string }>();
  assert.equal(tableRow?.name, 'hub_settings');
  invalidateRobotsBypassCache();
  metaDb.close();
});

test('robots-bypass effective cache isolates object scopes and bounds string scopes at 32 entries', async () => {
  invalidateRobotsBypassCache();
  let reads = 0;
  const scopeA = {};
  const scopeB = {};

  const depsFor = (cacheScope: object | string) => ({
    cacheScope,
    envRaw: 'env.owned-acme.com',
    getHubSetting: async () => {
      reads++;
      return null;
    },
  });

  // Object scopes cache independently and clear cleanly on invalidation.
  assert.deepEqual(await getEffectiveRobotsBypassHosts(depsFor(scopeA), 1_000), ['env.owned-acme.com']);
  assert.deepEqual(await getEffectiveRobotsBypassHosts(depsFor(scopeA), 2_000), ['env.owned-acme.com']);
  assert.equal(reads, 1);
  assert.deepEqual(await getEffectiveRobotsBypassHosts(depsFor(scopeB), 2_000), ['env.owned-acme.com']);
  assert.equal(reads, 2);

  invalidateRobotsBypassCache();
  assert.deepEqual(await getEffectiveRobotsBypassHosts(depsFor(scopeA), 2_500), ['env.owned-acme.com']);
  assert.equal(reads, 3);

  // String scopes are capped at 32 entries: inserting 33 distinct string scopes evicts the oldest one.
  reads = 0;
  for (let i = 0; i < 33; i++) {
    await getEffectiveRobotsBypassHosts(depsFor(`scope-${i}`), 10_000);
  }
  assert.equal(reads, 33);
  // Most recent scope is still cached (0 extra reads).
  await getEffectiveRobotsBypassHosts(depsFor('scope-32'), 10_500);
  assert.equal(reads, 33);
  // Oldest scope (`scope-0`) was evicted and must re-read storage.
  await getEffectiveRobotsBypassHosts(depsFor('scope-0'), 10_500);
  assert.equal(reads, 34);

  invalidateRobotsBypassCache();
});
