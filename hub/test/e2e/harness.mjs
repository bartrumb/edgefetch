import { createHash, randomBytes } from 'node:crypto';
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { gzipSync } from 'node:zlib';
import { build as esbuildBuild } from 'esbuild';
import { Miniflare, Response as MfResponse, convertV4MiniflareOptions } from 'miniflare';
import { createWorkerdWasmExternalPlugin } from '../../scripts/esbuild-wasm-plugin.mjs';
import { withTestNode } from '../helpers/miniflare-node.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
export const HUB_ROOT = resolve(HERE, '../..');
export const REPO_ROOT = resolve(HUB_ROOT, '..');
export const DEFAULT_HUB_ORIGIN = 'https://hub.example.com';
export const MAX_WASM_INPUT_BYTES = 4 * 1024 * 1024;

let cachedBundleState = null;
let bundleInitPromise = null;
let tempBundleDir = null;

function cleanupTempBundleDir() {
  if (tempBundleDir) {
    try {
      rmSync(tempBundleDir, { recursive: true, force: true });
    } catch {
      // Ignore cleanup errors on exit
    }
    tempBundleDir = null;
  }
}

process.once('exit', cleanupTempBundleDir);

export async function buildWorkerdBundle(outfile) {
  await esbuildBuild({
    entryPoints: [join(HUB_ROOT, 'test', 'helpers', 'e2e-worker-entry.ts')],
    bundle: true,
    platform: 'neutral',
    mainFields: ['module', 'main'],
    conditions: ['workerd', 'worker', 'browser'],
    format: 'esm',
    loader: { '.sql': 'text', '.yaml': 'text', '.yml': 'text' },
    plugins: [createWorkerdWasmExternalPlugin()],
    external: ['cloudflare:workers', 'cloudflare:workflows', 'node:*'],
    outfile,
  });
  return outfile;
}

async function ensureWorkerdModules() {
  if (cachedBundleState) {
    return cachedBundleState;
  }
  if (bundleInitPromise) {
    return bundleInitPromise;
  }

  bundleInitPromise = (async () => {
    const envWasm = process.env.EDGEFETCH_WASM_PATH;
    const wasmPath = envWasm ? resolve(envWasm) : join(HUB_ROOT, 'src', 'edgefetch-core.wasm');
    if (!existsSync(wasmPath)) {
      throw new Error(`Missing edgefetch-core.wasm at ${wasmPath}; run node scripts/build-wasm.mjs first.`);
    }

    const compiledManifestsPath = join(REPO_ROOT, 'internal', 'extract', 'manifests', 'compiled.json');
    if (!existsSync(compiledManifestsPath)) {
      throw new Error(`Missing compiled.json at ${compiledManifestsPath}; run node scripts/compile-manifests.mjs first.`);
    }

    let workerCode;
    const envBundle = process.env.EDGEFETCH_WORKERD_BUNDLE?.trim();
    if (envBundle) {
      const bundlePath = resolve(envBundle);
      if (!existsSync(bundlePath)) {
        throw new Error(`Missing EDGEFETCH_WORKERD_BUNDLE at ${bundlePath}`);
      }
      workerCode = readFileSync(bundlePath, 'utf8');
    } else {
      tempBundleDir = mkdtempSync(join(tmpdir(), 'edgefetch-e2e-w2-'));
      const outfile = join(tempBundleDir, 'workerd-index.mjs');
      try {
        await buildWorkerdBundle(outfile);
        workerCode = readFileSync(outfile, 'utf8');
      } finally {
        cleanupTempBundleDir();
      }
    }

    const wasmBytes = readFileSync(wasmPath);
    cachedBundleState = {
      workerCode,
      wasmBytes,
    };
    return cachedBundleState;
  })();

  try {
    return await bundleInitPromise;
  } catch (err) {
    bundleInitPromise = null;
    throw err;
  }
}

function splitMigrationStatements(sql) {
  return sql
    .replace(/\r\n/g, '\n')
    .split(/\n\s*\n/)
    .map((s) => s.trim())
    .filter(Boolean);
}

async function applySqlDir(db, dirPath) {
  if (!existsSync(dirPath)) return;
  const files = readdirSync(dirPath)
    .filter((f) => f.endsWith('.sql'))
    .sort();
  for (const file of files) {
    const sql = readFileSync(join(dirPath, file), 'utf8');
    const stmts = splitMigrationStatements(sql);
    for (const stmt of stmts) {
      await db.prepare(stmt).run();
    }
  }
}

export async function applyD1Migrations(mf) {
  const metaDb = await mf.getD1Database('META');
  const searchDb = await mf.getD1Database('SEARCH');
  await applySqlDir(metaDb, join(HUB_ROOT, 'migrations', 'meta'));
  await applySqlDir(searchDb, join(HUB_ROOT, 'migrations', 'search'));
}

function normalizeHeadersRecord(headers) {
  const out = {};
  if (!headers) return out;
  if (typeof headers.forEach === 'function') {
    headers.forEach((value, key) => {
      out[String(key).toLowerCase()] = String(value);
    });
    return out;
  }
  for (const [k, v] of Object.entries(headers)) {
    out[String(k).toLowerCase()] = String(v);
  }
  return out;
}

function toMfResponse(resLike) {
  if (resLike instanceof MfResponse) {
    return resLike;
  }
  if (resLike && typeof resLike === 'object' && 'status' in resLike && 'body' in resLike) {
    const status = resLike.status ?? 200;
    const headers = resLike.headers ?? {};
    const body =
      status === 204 || status === 301 || status === 302 || status === 303 || status === 307 || status === 308
        ? null
        : resLike.body;
    return new MfResponse(body, { status, headers });
  }
  return new MfResponse(String(resLike ?? ''), { status: 200 });
}

function decodeURIComponentSafe(value) {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

function matchesRoute(matcher, urlObj, req) {
  const method = (req.method || 'GET').toUpperCase();
  if (typeof matcher === 'string') {
    let normalizedHref = matcher;
    let normalizedOriginPath = matcher;
    try {
      const mUrl = new URL(matcher);
      normalizedHref = mUrl.href;
      normalizedOriginPath = `${mUrl.origin}${mUrl.pathname}`;
    } catch {
      // Non-URL string matcher
    }
    if (matcher.includes('?')) {
      return (
        req.url === matcher ||
        req.url === normalizedHref ||
        decodeURIComponentSafe(req.url) === decodeURIComponentSafe(matcher)
      );
    }
    const reqOriginPath = `${urlObj.origin}${urlObj.pathname}`;
    return (
      reqOriginPath === matcher ||
      reqOriginPath === normalizedOriginPath ||
      req.url === matcher ||
      req.url === normalizedHref ||
      decodeURIComponentSafe(reqOriginPath) === decodeURIComponentSafe(matcher) ||
      decodeURIComponentSafe(req.url) === decodeURIComponentSafe(matcher)
    );
  }
  if (matcher instanceof RegExp) {
    return matcher.test(req.url);
  }
  if (typeof matcher === 'function') {
    return Boolean(matcher(urlObj, req));
  }
  if (matcher && typeof matcher === 'object') {
    if (matcher.method && matcher.method.toUpperCase() !== method) return false;
    if (matcher.host && urlObj.hostname.toLowerCase() !== matcher.host.toLowerCase()) return false;
    if (matcher.origin && urlObj.origin.toLowerCase() !== matcher.origin.toLowerCase()) return false;
    if (matcher.pathname !== undefined && urlObj.pathname !== matcher.pathname) return false;
    if (matcher.path !== undefined && `${urlObj.pathname}${urlObj.search}` !== matcher.path) return false;
    if (matcher.search !== undefined && urlObj.search !== matcher.search) return false;
    if (matcher.prefix && !urlObj.pathname.startsWith(matcher.prefix) && !req.url.startsWith(matcher.prefix)) return false;
    if (typeof matcher.match === 'function' && !matcher.match(urlObj, req)) return false;
    return true;
  }
  return false;
}

function matchesLogHostOrPredicate(entry, hostOrMatcher, prefix) {
  if (typeof hostOrMatcher === 'function') {
    if (!hostOrMatcher(entry)) return false;
  } else if (hostOrMatcher instanceof RegExp) {
    if (!hostOrMatcher.test(entry.url) && !hostOrMatcher.test(entry.host)) return false;
  } else if (typeof hostOrMatcher === 'string') {
    if (entry.host !== hostOrMatcher.toLowerCase()) return false;
  }
  if (prefix !== undefined) {
    const decodedPrefix = decodeURIComponentSafe(prefix);
    const decodedDecodedPrefix = decodeURIComponentSafe(decodedPrefix);
    const decodedPathname = decodeURIComponentSafe(entry.pathname);
    const decodedDecodedPathname = decodeURIComponentSafe(decodedPathname);
    const decodedPathSearch = decodeURIComponentSafe(`${entry.pathname}${entry.search}`);
    const decodedDecodedPathSearch = decodeURIComponentSafe(decodedPathSearch);
    const decodedUrl = decodeURIComponentSafe(entry.url);
    const decodedDecodedUrl = decodeURIComponentSafe(decodedUrl);
    const matchedPrefix =
      entry.pathname.startsWith(prefix) ||
      `${entry.pathname}${entry.search}`.startsWith(prefix) ||
      entry.url.startsWith(prefix) ||
      decodedPathname.startsWith(prefix) ||
      decodedPathname.startsWith(decodedPrefix) ||
      decodedDecodedPathname.startsWith(decodedDecodedPrefix) ||
      decodedPathSearch.startsWith(prefix) ||
      decodedPathSearch.startsWith(decodedPrefix) ||
      decodedDecodedPathSearch.startsWith(decodedDecodedPrefix) ||
      decodedUrl.startsWith(prefix) ||
      decodedUrl.startsWith(decodedPrefix) ||
      decodedDecodedUrl.startsWith(decodedDecodedPrefix);
    if (!matchedPrefix) return false;
  }
  return true;
}

function normalizeSsePayload(rpcObj) {
  return `event: message\ndata: ${JSON.stringify(rpcObj)}\n\n`;
}

function sha256Base64Url(input) {
  return createHash('sha256').update(input).digest('base64url');
}

function normalizeMcpToolDef(tool) {
  if (typeof tool === 'string') {
    return {
      name: tool,
      description: `Tool ${tool}`,
      inputSchema: { type: 'object', properties: {} },
      annotations: { readOnlyHint: true, destructiveHint: false },
    };
  }
  const annotations = { ...(tool.annotations ?? {}) };
  if (tool.readOnlyHint !== undefined && annotations.readOnlyHint === undefined) {
    annotations.readOnlyHint = Boolean(tool.readOnlyHint);
  }
  if (tool.destructiveHint !== undefined && annotations.destructiveHint === undefined) {
    annotations.destructiveHint = Boolean(tool.destructiveHint);
  }
  return {
    name: tool.name,
    ...(tool.title ? { title: tool.title } : {}),
    description: tool.description ?? `Tool ${tool.name}`,
    inputSchema: tool.inputSchema ?? { type: 'object', properties: {} },
    annotations,
  };
}

export function createOutboundRouter(options = {}) {
  const defaultRobotsBody = options.defaultRobots ?? 'User-agent: *\nAllow: /\n';
  const requestLog = [];
  const routes = [];
  const robotsByHost = new Map();
  const llmsByHost = new Map();
  const mockGithubCodes = new Map();
  const mockGithubTokens = new Map();

  function addRoute(matcher, handler) {
    routes.push({ matcher, handler });
    return router;
  }

  const router = {
    requestLog,

    registerMockGitHubUser({ code, accessToken, id, login, avatarUrl, orgs = [] }) {
      const tok = accessToken ?? `gho_mock_${randomBytes(12).toString('hex')}`;
      const userObj = {
        id,
        login,
        ...(avatarUrl ? { avatar_url: avatarUrl } : {}),
      };
      if (code) {
        mockGithubCodes.set(code, { accessToken: tok, user: userObj, orgs });
      }
      mockGithubTokens.set(tok, { user: userObj, orgs });
      return tok;
    },

    setRobots(host, body, status = 200, headers = {}) {
      robotsByHost.set(host.toLowerCase(), {
        status,
        body,
        headers: { 'content-type': 'text/plain; charset=utf-8', ...headers },
      });
      return router;
    },

    setLlmsTxt(host, body, status = 200, headers = {}) {
      llmsByHost.set(host.toLowerCase(), {
        status,
        body,
        headers: { 'content-type': 'text/plain; charset=utf-8', ...headers },
      });
      return router;
    },

    route(matcher, handler) {
      return addRoute(matcher, handler);
    },

    html(matcher, body, init = {}) {
      return addRoute(matcher, () =>
        new MfResponse(body, {
          status: init.status ?? 200,
          headers: { 'content-type': 'text/html; charset=utf-8', ...(init.headers ?? {}) },
        }),
      );
    },

    json(matcher, data, init = {}) {
      const payload = typeof data === 'string' ? data : JSON.stringify(data);
      return addRoute(matcher, () =>
        new MfResponse(payload, {
          status: init.status ?? 200,
          headers: { 'content-type': 'application/json; charset=utf-8', ...(init.headers ?? {}) },
        }),
      );
    },

    xml(matcher, body, init = {}) {
      return addRoute(matcher, () =>
        new MfResponse(body, {
          status: init.status ?? 200,
          headers: { 'content-type': 'application/xml; charset=utf-8', ...(init.headers ?? {}) },
        }),
      );
    },

    text(matcher, body, init = {}) {
      return addRoute(matcher, () =>
        new MfResponse(body, {
          status: init.status ?? 200,
          headers: { 'content-type': 'text/plain; charset=utf-8', ...(init.headers ?? {}) },
        }),
      );
    },

    binary(matcher, bytes, contentType = 'application/pdf', init = {}) {
      return addRoute(matcher, () =>
        new MfResponse(bytes, {
          status: init.status ?? 200,
          headers: { 'content-type': contentType, ...(init.headers ?? {}) },
        }),
      );
    },

    redirect(matcher, location, status = 302, extraHeaders = {}) {
      return addRoute(matcher, () =>
        new MfResponse(null, {
          status,
          headers: { location, ...extraHeaders },
        }),
      );
    },

    status(matcher, statusCode, body = '', headers = {}) {
      return addRoute(matcher, () =>
        new MfResponse(statusCode === 204 ? null : body, {
          status: statusCode,
          headers,
        }),
      );
    },

    clearLog() {
      requestLog.length = 0;
    },

    getRequests(hostOrMatcher, prefix) {
      if (hostOrMatcher === undefined && prefix === undefined) {
        return [...requestLog];
      }
      return requestLog.filter((entry) => matchesLogHostOrPredicate(entry, hostOrMatcher, prefix));
    },

    countRequests(hostOrMatcher, prefix) {
      let count = 0;
      for (const entry of requestLog) {
        if (matchesLogHostOrPredicate(entry, hostOrMatcher, prefix)) {
          count++;
        }
      }
      return count;
    },

    assertNoHeader(headerName, secretSubstring) {
      if (!secretSubstring) {
        throw new Error('assertNoHeader requires a non-empty secretSubstring');
      }
      const targetHdr = String(headerName ?? '').toLowerCase();
      for (const entry of requestLog) {
        if (targetHdr === '*' || targetHdr === 'any') {
          if (
            (entry.url ?? '').includes(secretSubstring) ||
            (entry.search ?? '').includes(secretSubstring) ||
            (entry.bodyText ?? '').includes(secretSubstring)
          ) {
            throw new Error(`Secret substring leaked in outbound request ${entry.method} ${entry.url}`);
          }
          for (const [k, v] of Object.entries(entry.headers ?? {})) {
            if (String(v).includes(secretSubstring)) {
              throw new Error(`Secret substring leaked in header "${k}" on ${entry.method} ${entry.url}`);
            }
          }
        } else {
          const val = entry.headers?.[targetHdr];
          if (typeof val === 'string' && val.includes(secretSubstring)) {
            throw new Error(`Secret substring leaked in header "${targetHdr}" on ${entry.method} ${entry.url}`);
          }
        }
      }
    },

    assertNoLeak(secretSubstring) {
      if (!secretSubstring) {
        throw new Error('assertNoLeak requires a non-empty secretSubstring');
      }
      const variants = [secretSubstring];
      const encodedComponent = encodeURIComponent(secretSubstring);
      if (encodedComponent !== secretSubstring) {
        variants.push(encodedComponent);
      }
      const encodedUri = encodeURI(secretSubstring);
      if (encodedUri !== secretSubstring && encodedUri !== encodedComponent) {
        variants.push(encodedUri);
      }
      for (const variant of variants) {
        router.assertNoHeader('any', variant);
      }
    },

    /**
     * Mounts a mock downstream MCP server speaking Streamable HTTP (JSON or SSE) + optional OAuth 2.1 PRM/AS/DCR/Token.
     */
    mcpServer(baseUrl, config = {}) {
      const base = new URL(baseUrl);
      const resourceOrigin = base.origin;
      const resourcePath = base.pathname || '/';
      const pathSuffix = resourcePath !== '/' ? resourcePath.replace(/\/+$/, '') : '';
      const transport = config.transport ?? (config.sse ? 'sse' : 'streamable-http');
      const useSse = config.sse === true || transport === 'sse';
      const normalizedTools = (config.tools ?? []).map(normalizeMcpToolDef);
      const calls = [];
      const registeredClients = new Map();
      const issuedCodes = new Map();
      const issuedTokens = new Map();
      const validBearers = new Set(
        Array.isArray(config.validTokens)
          ? config.validTokens
          : config.expectedBearer
            ? [config.expectedBearer]
            : [],
      );

      let oauthState = null;
      if (config.oauth) {
        const oauthCfg = config.oauth === true ? {} : config.oauth;
        const authOrigin = (oauthCfg.authOrigin ?? resourceOrigin).replace(/\/+$/, '');
        const issuer = (oauthCfg.issuer ?? authOrigin).replace(/\/+$/, '');
        const scopesSupported = oauthCfg.scopes ?? ['mcp:read', 'mcp:write'];
        const allowDcr = oauthCfg.dcr !== false;
        const registrationEndpoint = oauthCfg.registrationEndpoint ?? (allowDcr ? `${authOrigin}/oauth/register` : undefined);
        const authorizationEndpoint = oauthCfg.authorizationEndpoint ?? `${authOrigin}/oauth/authorize`;
        const tokenEndpoint = oauthCfg.tokenEndpoint ?? `${authOrigin}/oauth/token`;
        const validRefreshTokens = new Map();

        if (Array.isArray(oauthCfg.validTokens)) {
          for (const t of oauthCfg.validTokens) validBearers.add(t);
        }

        const prmPayload = oauthCfg.prm ?? {
          resource: oauthCfg.resource ?? baseUrl,
          authorization_servers: [issuer],
          bearer_methods_supported: ['header'],
          scopes_supported: scopesSupported,
        };
        const asPayload = oauthCfg.asMetadata ?? {
          issuer,
          authorization_endpoint: authorizationEndpoint,
          token_endpoint: tokenEndpoint,
          ...(registrationEndpoint ? { registration_endpoint: registrationEndpoint } : {}),
          response_types_supported: ['code'],
          grant_types_supported: ['authorization_code', 'refresh_token'],
          code_challenge_methods_supported: oauthCfg.codeChallengeMethods ?? ['S256'],
          token_endpoint_auth_methods_supported: ['none'],
          scopes_supported: scopesSupported,
        };

        if (pathSuffix) {
          addRoute(`${resourceOrigin}/.well-known/oauth-protected-resource${pathSuffix}`, () =>
            new MfResponse(JSON.stringify(prmPayload), {
              status: 200,
              headers: { 'content-type': 'application/json' },
            }),
          );
        }
        addRoute(`${resourceOrigin}/.well-known/oauth-protected-resource`, () =>
          new MfResponse(JSON.stringify(prmPayload), {
            status: 200,
            headers: { 'content-type': 'application/json' },
          }),
        );

        const issuerUrlObj = new URL(issuer);
        const issuerPath = issuerUrlObj.pathname !== '/' ? issuerUrlObj.pathname.replace(/\/+$/, '') : '';
        const asUrl = issuerPath
          ? `${authOrigin}/.well-known/oauth-authorization-server${issuerPath}`
          : `${authOrigin}/.well-known/oauth-authorization-server`;
        addRoute(asUrl, () =>
          new MfResponse(JSON.stringify(asPayload), {
            status: 200,
            headers: { 'content-type': 'application/json' },
          }),
        );
        addRoute(`${authOrigin}/.well-known/openid-configuration`, () =>
          new MfResponse(JSON.stringify(asPayload), {
            status: 200,
            headers: { 'content-type': 'application/json' },
          }),
        );

        if (registrationEndpoint) {
          addRoute({ method: 'POST', match: (u) => u.origin + u.pathname === new URL(registrationEndpoint).origin + new URL(registrationEndpoint).pathname }, async (_u, req) => {
            const body = await req.json().catch(() => ({}));
            const clientId = oauthCfg.clientId ?? `dcr_client_${registeredClients.size + 1}_${randomBytes(4).toString('hex')}`;
            const clientRecord = {
              client_id: clientId,
              client_name: body.client_name ?? 'EdgeFetch Federated MCP Hub',
              redirect_uris: body.redirect_uris ?? [],
              grant_types: body.grant_types ?? ['authorization_code', 'refresh_token'],
              response_types: body.response_types ?? ['code'],
              token_endpoint_auth_method: 'none',
            };
            registeredClients.set(clientId, clientRecord);
            return new MfResponse(JSON.stringify(clientRecord), {
              status: 201,
              headers: { 'content-type': 'application/json' },
            });
          });
        }

        addRoute({ method: 'GET', match: (u) => u.origin + u.pathname === new URL(authorizationEndpoint).origin + new URL(authorizationEndpoint).pathname }, (u) => {
          const redirectUri = u.searchParams.get('redirect_uri');
          const state = u.searchParams.get('state') ?? '';
          const clientId = u.searchParams.get('client_id') ?? '';
          const codeChallenge = u.searchParams.get('code_challenge') ?? '';
          const codeChallengeMethod = u.searchParams.get('code_challenge_method') ?? '';
          const resource = u.searchParams.get('resource') ?? '';
          const scope = u.searchParams.get('scope') ?? scopesSupported.join(' ');
          const code = `mock_mcp_code_${randomBytes(8).toString('hex')}`;
          issuedCodes.set(code, {
            clientId,
            redirectUri,
            codeChallenge,
            codeChallengeMethod,
            resource,
            scope,
            used: false,
          });
          if (redirectUri) {
            const cb = new URL(redirectUri);
            cb.searchParams.set('code', code);
            if (state) cb.searchParams.set('state', state);
            cb.searchParams.set('iss', issuer);
            return new MfResponse(null, { status: 302, headers: { location: cb.toString() } });
          }
          return new MfResponse(JSON.stringify({ code, state, iss: issuer }), {
            status: 200,
            headers: { 'content-type': 'application/json' },
          });
        });

        addRoute({ method: 'POST', match: (u) => u.origin + u.pathname === new URL(tokenEndpoint).origin + new URL(tokenEndpoint).pathname }, async (_u, req) => {
          const text = await req.text();
          const params = new URLSearchParams(text);
          const grantType = params.get('grant_type');
          if (grantType === 'authorization_code') {
            const code = params.get('code') ?? '';
            const verifier = params.get('code_verifier') ?? '';
            const clientId = params.get('client_id') ?? '';
            const codeRecord = issuedCodes.get(code);
            if (codeRecord) {
              if (codeRecord.used) {
                return new MfResponse(JSON.stringify({ error: 'invalid_grant', error_description: 'code already used' }), {
                  status: 400,
                  headers: { 'content-type': 'application/json' },
                });
              }
              if (codeRecord.clientId && clientId !== codeRecord.clientId) {
                return new MfResponse(JSON.stringify({ error: 'invalid_grant', error_description: 'client_id mismatch' }), {
                  status: 400,
                  headers: { 'content-type': 'application/json' },
                });
              }
              if (codeRecord.codeChallenge) {
                const expectedChallenge = sha256Base64Url(verifier);
                if (expectedChallenge !== codeRecord.codeChallenge) {
                  return new MfResponse(JSON.stringify({ error: 'invalid_grant', error_description: 'PKCE S256 mismatch' }), {
                    status: 400,
                    headers: { 'content-type': 'application/json' },
                  });
                }
              }
              codeRecord.used = true;
            } else if (!oauthCfg.allowArbitraryCode) {
              return new MfResponse(JSON.stringify({ error: 'invalid_grant', error_description: 'unknown code' }), {
                status: 400,
                headers: { 'content-type': 'application/json' },
              });
            }

            const accessToken =
              typeof oauthCfg.mintAccessToken === 'function'
                ? oauthCfg.mintAccessToken({ clientId, code })
                : `mcp_at_${randomBytes(12).toString('hex')}`;
            const refreshToken = `mcp_rt_${randomBytes(12).toString('hex')}`;
            validBearers.add(accessToken);
            validRefreshTokens.set(refreshToken, { clientId, scope: codeRecord?.scope ?? scopesSupported.join(' ') });
            const tokenRes = {
              access_token: accessToken,
              token_type: 'Bearer',
              expires_in: oauthCfg.expiresIn ?? 3600,
              refresh_token: refreshToken,
              scope: codeRecord?.scope ?? scopesSupported.join(' '),
            };
            issuedTokens.set(accessToken, tokenRes);
            return new MfResponse(JSON.stringify(tokenRes), {
              status: 200,
              headers: { 'content-type': 'application/json' },
            });
          }

          if (grantType === 'refresh_token') {
            const rt = params.get('refresh_token') ?? '';
            const clientId = params.get('client_id') ?? '';
            const rtRec = validRefreshTokens.get(rt);
            if (!rtRec && !oauthCfg.allowArbitraryRefresh) {
              return new MfResponse(JSON.stringify({ error: 'invalid_grant', error_description: 'invalid refresh_token' }), {
                status: 400,
                headers: { 'content-type': 'application/json' },
              });
            }
            validRefreshTokens.delete(rt);
            const nextAt = `mcp_at_${randomBytes(12).toString('hex')}`;
            const nextRt = `mcp_rt_${randomBytes(12).toString('hex')}`;
            validBearers.add(nextAt);
            validRefreshTokens.set(nextRt, { clientId, scope: rtRec?.scope ?? scopesSupported.join(' ') });
            const tokenRes = {
              access_token: nextAt,
              token_type: 'Bearer',
              expires_in: oauthCfg.expiresIn ?? 3600,
              refresh_token: nextRt,
              scope: rtRec?.scope ?? scopesSupported.join(' '),
            };
            issuedTokens.set(nextAt, tokenRes);
            return new MfResponse(JSON.stringify(tokenRes), {
              status: 200,
              headers: { 'content-type': 'application/json' },
            });
          }

          return new MfResponse(JSON.stringify({ error: 'unsupported_grant_type' }), {
            status: 400,
            headers: { 'content-type': 'application/json' },
          });
        });

        oauthState = {
          authOrigin,
          issuer,
          authorizationEndpoint,
          tokenEndpoint,
          registrationEndpoint,
          registeredClients,
          issuedCodes,
          issuedTokens,
        };
      }

      const endpointMatcher = (urlObj, req) => {
        if (urlObj.origin !== resourceOrigin) return false;
        const p = urlObj.pathname || '/';
        if (p !== resourcePath && p.replace(/\/+$/, '') !== resourcePath.replace(/\/+$/, '')) return false;
        return req.method === 'POST' || (transport === 'sse' && req.method === 'GET');
      };

      addRoute(endpointMatcher, async (urlObj, req) => {
        const hdrs = normalizeHeadersRecord(req.headers);

        if (config.requireAuth || config.oauth || validBearers.size > 0) {
          const authHdr = hdrs.authorization ?? '';
          const m = /^Bearer\s+(.+)$/i.exec(authHdr);
          const token = m?.[1]?.trim() ?? '';
          const customOk = typeof config.validateAuth === 'function' ? await config.validateAuth(hdrs, req) : null;
          const authorized = customOk !== null ? Boolean(customOk) : Boolean(token && validBearers.has(token));
          if (!authorized) {
            return new MfResponse(JSON.stringify({ error: 'unauthorized' }), {
              status: 401,
              headers: {
                'content-type': 'application/json',
                'www-authenticate': `Bearer resource_metadata="${resourceOrigin}/.well-known/oauth-protected-resource"`,
              },
            });
          }
        }

        if (req.method === 'GET' && transport === 'sse') {
          const sseInfo = `event: endpoint\ndata: ${resourcePath}\n\n`;
          return new MfResponse(sseInfo, {
            status: 200,
            headers: { 'content-type': 'text/event-stream; charset=utf-8' },
          });
        }

        let rpc;
        try {
          rpc = await req.json();
        } catch {
          return new MfResponse(JSON.stringify({ jsonrpc: '2.0', id: null, error: { code: -32700, message: 'Parse error' } }), {
            status: 400,
            headers: { 'content-type': 'application/json' },
          });
        }

        const sessionHdr = hdrs['mcp-session-id'];
        if (config.requireSessionInit && rpc.method !== 'initialize' && !sessionHdr) {
          return new MfResponse(
            JSON.stringify({
              jsonrpc: '2.0',
              id: rpc.id ?? null,
              error: { code: -32000, message: 'Session not initialized; initialize required' },
            }),
            { status: 400, headers: { 'content-type': 'application/json' } },
          );
        }

        const respondRpc = (payload, extraHeaders = {}) => {
          if (useSse) {
            return new MfResponse(normalizeSsePayload(payload), {
              status: 200,
              headers: { 'content-type': 'text/event-stream; charset=utf-8', ...extraHeaders },
            });
          }
          return new MfResponse(JSON.stringify(payload), {
            status: 200,
            headers: { 'content-type': 'application/json; charset=utf-8', ...extraHeaders },
          });
        };

        if (rpc.method === 'initialize') {
          const sessId = typeof config.sessionId === 'string' ? config.sessionId : `sess_${randomBytes(6).toString('hex')}`;
          return respondRpc(
            {
              jsonrpc: '2.0',
              id: rpc.id,
              result: {
                protocolVersion: config.protocolVersion ?? '2025-03-26',
                capabilities: { tools: {} },
                serverInfo: config.serverInfo ?? { name: config.name ?? base.hostname, version: config.version ?? '1.0.0' },
              },
            },
            config.sessionId === false ? {} : { 'mcp-session-id': sessId },
          );
        }

        if (rpc.method === 'notifications/initialized') {
          return new MfResponse(null, { status: 202 });
        }

        if (rpc.method === 'tools/list') {
          return respondRpc({
            jsonrpc: '2.0',
            id: rpc.id,
            result: { tools: normalizedTools },
          });
        }

        if (rpc.method === 'tools/call') {
          const toolName = rpc.params?.name ?? '';
          const toolArgs = rpc.params?.arguments ?? {};
          calls.push({ name: toolName, arguments: toolArgs, headers: hdrs, timestamp: Date.now() });

          if (typeof config.onToolCall === 'function') {
            const custom = await config.onToolCall(toolName, toolArgs, req, urlObj);
            if (custom instanceof MfResponse) return custom;
            if (custom && typeof custom === 'object' && 'jsonrpc' in custom) {
              return respondRpc(custom);
            }
            if (custom && typeof custom === 'object' && 'error' in custom && !('content' in custom)) {
              return respondRpc({ jsonrpc: '2.0', id: rpc.id, error: custom.error });
            }
            const resultObj =
              custom && typeof custom === 'object' && 'content' in custom
                ? custom
                : { content: [{ type: 'text', text: typeof custom === 'string' ? custom : JSON.stringify(custom ?? {}) }] };
            return respondRpc({ jsonrpc: '2.0', id: rpc.id, result: resultObj });
          }

          const mapped = config.toolResponses?.[toolName];
          if (mapped !== undefined) {
            const val = typeof mapped === 'function' ? await mapped(toolArgs, req, urlObj) : mapped;
            if (val && typeof val === 'object' && 'error' in val && !('content' in val)) {
              return respondRpc({ jsonrpc: '2.0', id: rpc.id, error: val.error });
            }
            const resultObj =
              val && typeof val === 'object' && 'content' in val
                ? val
                : { content: [{ type: 'text', text: typeof val === 'string' ? val : JSON.stringify(val) }] };
            return respondRpc({ jsonrpc: '2.0', id: rpc.id, result: resultObj });
          }

          const toolExists = normalizedTools.some((t) => t.name === toolName);
          if (!toolExists) {
            return respondRpc({
              jsonrpc: '2.0',
              id: rpc.id,
              error: { code: -32601, message: `Unknown tool: ${toolName}` },
            });
          }

          return respondRpc({
            jsonrpc: '2.0',
            id: rpc.id,
            result: {
              content: [{ type: 'text', text: JSON.stringify({ ok: true, tool: toolName, arguments: toolArgs }) }],
            },
          });
        }

        return respondRpc({
          jsonrpc: '2.0',
          id: rpc.id ?? null,
          error: { code: -32601, message: `Method not found: ${rpc.method}` },
        });
      });

      return {
        baseUrl,
        transport,
        calls,
        validBearers,
        oauth: oauthState,
        addValidToken(tok) {
          validBearers.add(tok);
        },
        revokeToken(tok) {
          validBearers.delete(tok);
        },
      };
    },

    async handle(req) {
      const urlObj = new URL(req.url);
      const host = urlObj.hostname.toLowerCase();
      const method = (req.method || 'GET').toUpperCase();
      const headers = normalizeHeadersRecord(req.headers);

      let bodyText = '';
      if (method !== 'GET' && method !== 'HEAD' && req.body) {
        try {
          bodyText = await req.clone().text();
        } catch {
          bodyText = '';
        }
      }

      requestLog.push({
        url: req.url,
        method,
        headers,
        host,
        pathname: urlObj.pathname,
        search: urlObj.search,
        timestamp: Date.now(),
        bodyText,
      });

      // Check explicit routes in reverse order so later overrides win.
      for (let i = routes.length - 1; i >= 0; i--) {
        const entry = routes[i];
        if (matchesRoute(entry.matcher, urlObj, req)) {
          const res = typeof entry.handler === 'function' ? await entry.handler(urlObj, req, MfResponse) : entry.handler;
          return toMfResponse(res);
        }
      }

      // Built-in mock GitHub OAuth endpoints ONLY for codes/tokens registered by `registerMockGitHubUser()`.
      if (host === 'github.com' && urlObj.pathname === '/login/oauth/access_token' && method === 'POST') {
        const params = new URLSearchParams(bodyText);
        const code = params.get('code') ?? '';
        const reg = mockGithubCodes.get(code);
        if (reg) {
          mockGithubCodes.delete(code);
          return new MfResponse(JSON.stringify({ access_token: reg.accessToken, token_type: 'bearer', scope: 'read:user' }), {
            status: 200,
            headers: { 'content-type': 'application/json' },
          });
        }
      }
      if (host === 'api.github.com' && urlObj.pathname === '/user' && method === 'GET') {
        const m = /^Bearer\s+(.+)$/i.exec(headers.authorization ?? '');
        const tok = m?.[1]?.trim() ?? '';
        const rec = mockGithubTokens.get(tok);
        if (rec) {
          return new MfResponse(JSON.stringify(rec.user), {
            status: 200,
            headers: { 'content-type': 'application/json' },
          });
        }
      }
      if (host === 'api.github.com' && urlObj.pathname === '/user/orgs' && method === 'GET') {
        const m = /^Bearer\s+(.+)$/i.exec(headers.authorization ?? '');
        const tok = m?.[1]?.trim() ?? '';
        const rec = mockGithubTokens.get(tok);
        if (rec) {
          return new MfResponse(JSON.stringify(rec.orgs.map((login) => ({ login }))), {
            status: 200,
            headers: { 'content-type': 'application/json' },
          });
        }
      }

      if (urlObj.pathname === '/robots.txt') {
        const override = robotsByHost.get(host);
        if (override) {
          return new MfResponse(override.body, { status: override.status, headers: override.headers });
        }
        return new MfResponse(defaultRobotsBody, {
          status: 200,
          headers: { 'content-type': 'text/plain; charset=utf-8' },
        });
      }

      if (urlObj.pathname === '/llms.txt') {
        const override = llmsByHost.get(host);
        if (override) {
          return new MfResponse(override.body, { status: override.status, headers: override.headers });
        }
        return new MfResponse('not found', {
          status: 404,
          headers: { 'content-type': 'text/plain; charset=utf-8' },
        });
      }

      return new MfResponse(`Not Found: ${req.url}`, {
        status: 404,
        headers: { 'content-type': 'text/plain; charset=utf-8' },
      });
    },
  };

  return router;
}

async function parseDispatchResponse(res) {
  const text = await res.text();
  let body = text;
  try {
    body = text ? JSON.parse(text) : null;
  } catch {
    body = text;
  }
  return {
    status: res.status,
    headers: normalizeHeadersRecord(res.headers),
    body,
    rawText: text,
  };
}

function deriveNumericGithubId(userId) {
  const direct = /^gh_([1-9][0-9]{0,19})$/.exec(String(userId));
  if (direct) return Number(direct[1]);
  const digest = createHash('sha256').update(String(userId)).digest();
  const num = (digest.readUInt32BE(0) % 8_000_000) + 100_000;
  return num;
}

function sanitizeGithubLogin(raw) {
  const cleaned = String(raw)
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 32);
  return cleaned || 'test-user';
}

function extractSetCookiePairs(res) {
  const pairs = [];
  if (typeof res.headers.getSetCookie === 'function') {
    for (const c of res.headers.getSetCookie()) {
      const pair = c.split(';')[0]?.trim();
      if (pair) pairs.push(pair);
    }
    return pairs;
  }
  const single = res.headers.get('set-cookie');
  if (single) {
    const pair = single.split(';')[0]?.trim();
    if (pair) pairs.push(pair);
  }
  return pairs;
}

export async function connectMockAgent(mf, options = {}) {
  const origin = options.origin ?? DEFAULT_HUB_ORIGIN;
  const site = options.site ?? 'site-1';
  const agentToken = options.agentToken;
  if (!agentToken) {
    throw new Error('connectMockAgent requires options.agentToken');
  }
  const capabilities = options.capabilities ?? 'artifacts-v1,browser-v1,pdf-v1';

  const res = await mf.dispatchFetch(`${origin}/agent/ws`, {
    headers: {
      upgrade: 'websocket',
      authorization: `Bearer ${agentToken}`,
      'x-agent-site': site,
      'x-agent-arch': options.arch ?? 'amd64',
      'x-agent-version': options.version ?? '1.1.0',
      'x-agent-capabilities': capabilities,
    },
  });
  if (res.status !== 101 || !res.webSocket) {
    throw new Error(`Failed to connect mock agent WebSocket: status=${res.status}`);
  }
  const ws = res.webSocket;
  ws.accept();

  const frames = [];
  let closed = false;

  const sha256Hex = (buf) => createHash('sha256').update(buf).digest('hex');

  ws.addEventListener('message', async (event) => {
    const raw = String(event.data);
    if (!raw.includes('"dispatch"')) return;
    const msg = JSON.parse(raw);
    const parsedCall = typeof msg.call === 'string' ? JSON.parse(msg.call) : (msg.call ?? {});
    frames.push({ msg, call: parsedCall, rawBytes: Buffer.byteLength(raw) });

    if (typeof options.onDispatch === 'function') {
      const helpers = {
        call: parsedCall,
        async uploadArtifact(rawData, artOpts = {}) {
          const rawBuf = typeof rawData === 'string' ? Buffer.from(rawData, 'utf8') : Buffer.from(rawData);
          const gz = gzipSync(rawBuf);
          const blobSha256 = sha256Hex(gz);
          const contentSha256 = sha256Hex(rawBuf);
          const retention = artOpts.retention ?? msg.artifacts?.retention ?? 'transient';
          const requestId = artOpts.requestId ?? parsedCall.requests?.[0]?.id ?? 'scrape-1';
          const upRes = await mf.dispatchFetch(`${origin}/agent/artifacts/${blobSha256}`, {
            method: 'PUT',
            headers: {
              authorization: `Bearer ${agentToken}`,
              'x-agent-site': site,
              'x-job-id': msg.jobId,
              'x-job-nonce': msg.jobNonce,
              'x-request-id': requestId,
              'x-content-sha256': contentSha256,
              'x-content-bytes': String(rawBuf.byteLength),
              'x-artifact-retention': retention,
              'content-type': 'application/gzip',
              'content-length': String(gz.byteLength),
            },
            body: gz,
          });
          if (upRes.status !== 200) {
            throw new Error(`Mock agent artifact upload failed: ${upRes.status} ${await upRes.text()}`);
          }
          return {
            blobSha256,
            contentSha256,
            contentBytes: rawBuf.byteLength,
            storedBytes: gz.byteLength,
            encoding: 'gzip',
            retention,
          };
        },
        async sendReply(replyPayload, replyOpts = {}) {
          const jsonStr = typeof replyPayload === 'string' ? replyPayload : JSON.stringify(replyPayload);
          const body = replyOpts.gzip ? gzipSync(jsonStr) : jsonStr;
          const headers = {
            authorization: `Bearer ${agentToken}`,
            'x-agent-site': site,
            'x-job-id': msg.jobId,
            'x-job-nonce': msg.jobNonce,
            'content-type': 'application/json',
            ...(replyOpts.gzip ? { 'content-encoding': 'gzip' } : {}),
            ...(replyOpts.headers ?? {}),
          };
          return await mf.dispatchFetch(`${origin}/agent/reply`, {
            method: 'POST',
            headers,
            body,
          });
        },
      };
      await options.onDispatch(msg, helpers);
    }
  });

  ws.addEventListener('close', () => {
    closed = true;
  });

  return {
    ws,
    frames,
    close(code = 1000, reason = 'done') {
      if (!closed) {
        closed = true;
        try {
          ws.close(code, reason);
        } catch {
          // Ignore close error if already closing/closed
        }
      }
    },
  };
}

let hubCounter = 0;

export async function createHubInstance(options = {}) {
  const router = options.router ?? createOutboundRouter();
  const withMigrations = options.withMigrations !== false;
  const callerToken = options.callerToken ?? randomBytes(24).toString('hex');
  const agentToken = options.agentToken ?? randomBytes(24).toString('hex');
  const mcpToken = options.mcpToken === null ? undefined : (options.mcpToken ?? randomBytes(24).toString('hex'));
  const sessionSecret = options.sessionSecret === null ? undefined : (options.sessionSecret ?? randomBytes(32).toString('hex'));
  const vaultMasterKey =
    options.vaultMasterKey === null ? undefined : (options.vaultMasterKey ?? randomBytes(32).toString('base64url'));
  const origin = options.origin ?? DEFAULT_HUB_ORIGIN;

  const { workerCode, wasmBytes } = await ensureWorkerdModules();
  const workerName = options.name ?? `edgefetch-e2e-w2-${++hubCounter}`;

  const rawBindings = {
    CALLER_TOKEN: callerToken,
    AGENT_TOKENS: JSON.stringify({ 'site-1': agentToken }),
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    ...(mcpToken ? { MCP_TOKEN: mcpToken } : {}),
    ...(sessionSecret ? { SESSION_SECRET: sessionSecret } : {}),
    ...(vaultMasterKey ? { VAULT_MASTER_KEY: vaultMasterKey } : {}),
    ...(options.dataGovApiKey ? { DATA_GOV_API_KEY: options.dataGovApiKey } : {}),
    // Glama's directory API needs a key (v2.8.27+); without it the hub skips Glama entirely.
    ...(options.glamaApiKey ? { GLAMA_API_KEY: options.glamaApiKey } : {}),
    // Default EDGEFETCH_ALLOW_PAGE_KEY_TWINS unset/OFF unless test explicitly enables it!
    ...(options.allowPageKeyTwins === true ? { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '1' } : {}),
    ...(options.allowPageKeyTwins === false ? { EDGEFETCH_ALLOW_PAGE_KEY_TWINS: '0' } : {}),
    ...(options.multiUser !== false
      ? {
          GITHUB_CLIENT_ID: options.githubClientId ?? 'gh_client_e2e',
          GITHUB_CLIENT_SECRET: options.githubClientSecret ?? 'gh_secret_e2e_0123456789abcdef',
          GITHUB_OWNER_ID: options.githubOwnerId ?? '900001',
          SIGNUP_MODE: options.signupMode ?? 'open',
        }
      : {}),
    ...(options.bindings ?? {}),
  };

  // Strip null/undefined bindings so tests can explicitly unset defaults.
  const bindings = {};
  for (const [k, v] of Object.entries(rawBindings)) {
    if (v !== undefined && v !== null) {
      bindings[k] = v;
    }
  }

  const mf = new Miniflare(
    convertV4MiniflareOptions({
      workers: [
        {
          name: workerName,
          modules: [
            { type: 'ESModule', path: 'entry.mjs', contents: workerCode },
            { type: 'CompiledWasm', path: 'edgefetch-core.wasm', contents: wasmBytes },
          ],
          compatibilityDate: '2026-10-01',
          durableObjects: {
            AGENT_HUB: { className: 'AgentHubDO', useSQLite: true },
          },
          r2Buckets: ['ARTIFACTS'],
          d1Databases: ['META', 'SEARCH'],
          bindings,
          outboundService: withTestNode((req) => router.handle(req), bindings.USER_AGENT),
        },
      ],
    }),
  );

  let disposed = false;
  let rpcSeq = 0;
  const connectedAgents = [];

  try {
    if (withMigrations) {
      await applyD1Migrations(mf);
    }

    const authHeaders = (opts = {}) => {
      const hdrs = {
        'content-type': 'application/json',
      };
      if (!opts.noAuth) {
        hdrs.authorization = `Bearer ${opts.token ?? callerToken}`;
      }
      if (opts.headers) {
        for (const [k, v] of Object.entries(opts.headers)) {
          hdrs[k.toLowerCase()] = v;
        }
      }
      return hdrs;
    };

    const dispatch = async (path, init = {}) => {
      return mf.dispatchFetch(`${origin}${path}`, { redirect: 'manual', ...init });
    };

    const postJson = async (path, payload, opts = {}) => {
      const res = await dispatch(path, {
        method: opts.method ?? 'POST',
        headers: authHeaders(opts),
        body: payload === undefined ? undefined : JSON.stringify(payload),
      });
      return parseDispatchResponse(res);
    };

    const getJson = async (path, opts = {}) => {
      const res = await dispatch(path, {
        method: 'GET',
        headers: authHeaders(opts),
      });
      return parseDispatchResponse(res);
    };

    const adminLogin = async (loginOpts = {}) => {
      const targetUser = loginOpts.userId ?? 'owner';
      if (targetUser === 'owner' && !loginOpts.viaGitHub) {
        const loginRes = await dispatch('/admin/login', {
          method: 'POST',
          headers: {
            origin,
            'content-type': 'application/x-www-form-urlencoded',
          },
          body: new URLSearchParams({ token: loginOpts.token ?? callerToken }).toString(),
        });
        if (loginRes.status !== 302) {
          throw new Error(`Admin owner login failed: status=${loginRes.status} body=${await loginRes.text()}`);
        }
        const cookiePairs = extractSetCookiePairs(loginRes);
        const cookieHeader = cookiePairs.join('; ');
        const dashRes = await dispatch('/admin', { headers: { cookie: cookieHeader } });
        const dashHtml = await dashRes.text();
        const csrf = /const\s+CSRF\s*=\s*"([^"]+)"/.exec(dashHtml)?.[1] ?? '';
        if (!csrf) {
          throw new Error('Failed to extract CSRF token from /admin dashboard');
        }
        return {
          userId: 'owner',
          role: 'owner',
          cookie: cookieHeader,
          csrf,
        };
      }

      const ghId = loginOpts.githubId ?? deriveNumericGithubId(targetUser);
      const ghLogin = loginOpts.githubLogin ?? sanitizeGithubLogin(targetUser);
      const ghCode = `ef_mock_gh_${randomBytes(10).toString('hex')}`;
      router.registerMockGitHubUser({
        code: ghCode,
        id: ghId,
        login: ghLogin,
        orgs: loginOpts.orgs ?? [],
      });

      const startRes = await dispatch('/admin/auth/github', { method: 'GET' });
      if (startRes.status !== 302) {
        throw new Error(`GitHub OAuth start failed: status=${startRes.status} body=${await startRes.text()}`);
      }
      const stateCookie = extractSetCookiePairs(startRes).join('; ');
      const authLoc = new URL(startRes.headers.get('location'));
      const state = authLoc.searchParams.get('state') ?? '';

      const cbRes = await dispatch(
        `/admin/auth/github/callback?code=${encodeURIComponent(ghCode)}&state=${encodeURIComponent(state)}&iss=${encodeURIComponent('https://github.com/login/oauth')}`,
        {
          method: 'GET',
          headers: { cookie: stateCookie },
        },
      );
      if (cbRes.status !== 302) {
        throw new Error(`GitHub OAuth callback failed: status=${cbRes.status} body=${await cbRes.text()}`);
      }
      const adminCookie = extractSetCookiePairs(cbRes).join('; ');
      const dashRes = await dispatch('/admin', { headers: { cookie: adminCookie } });
      const dashHtml = await dashRes.text();
      const csrf = /const\s+CSRF\s*=\s*"([^"]+)"/.exec(dashHtml)?.[1] ?? '';
      if (!csrf) {
        throw new Error('Failed to extract CSRF token from multi-user /admin dashboard');
      }
      return {
        userId: `gh_${ghId}`,
        requestedUserId: targetUser,
        githubId: ghId,
        githubLogin: ghLogin,
        role: String(ghId) === String(bindings.GITHUB_OWNER_ID ?? '') ? 'owner' : 'member',
        cookie: adminCookie,
        csrf,
      };
    };

    const mintOAuthToken = async (oauthOpts = {}) => {
      const scopes = Array.isArray(oauthOpts.scopes)
        ? oauthOpts.scopes
        : typeof oauthOpts.scope === 'string'
          ? oauthOpts.scope.split(/\s+/).filter(Boolean)
          : ['crawl:read', 'crawl:fetch', 'mcp:call'];
      const redirectUri = oauthOpts.redirectUri ?? 'http://127.0.0.1:9999/cb';
      const clientName = oauthOpts.clientName ?? `E2E Client (${oauthOpts.userId ?? 'owner'})`;

      const regRes = await dispatch('/oauth/register', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ client_name: clientName, redirect_uris: [redirectUri] }),
      });
      if (regRes.status !== 201) {
        throw new Error(`OAuth DCR failed: status=${regRes.status} body=${await regRes.text()}`);
      }
      const regJson = await regRes.json();
      const clientId = regJson.client_id;

      let session = oauthOpts.session ?? null;
      if (!session && oauthOpts.userId && oauthOpts.userId !== 'owner') {
        session = await adminLogin({
          userId: oauthOpts.userId,
          githubId: oauthOpts.githubId,
          githubLogin: oauthOpts.githubLogin,
          orgs: oauthOpts.orgs,
        });
      }

      const verifier = oauthOpts.codeVerifier ?? randomBytes(32).toString('base64url');
      const challenge = sha256Base64Url(verifier);
      const state = randomBytes(12).toString('hex');

      const authUrl = new URL(`${origin}/oauth/authorize`);
      authUrl.searchParams.set('response_type', 'code');
      authUrl.searchParams.set('client_id', clientId);
      authUrl.searchParams.set('redirect_uri', redirectUri);
      authUrl.searchParams.set('code_challenge', challenge);
      authUrl.searchParams.set('code_challenge_method', 'S256');
      authUrl.searchParams.set('scope', scopes.join(' '));
      authUrl.searchParams.set('state', state);
      if (oauthOpts.resource) {
        authUrl.searchParams.set('resource', oauthOpts.resource);
      }

      const authGetRes = await dispatch(`${authUrl.pathname}${authUrl.search}`, {
        method: 'GET',
        headers: session ? { cookie: session.cookie } : {},
      });
      if (authGetRes.status !== 200) {
        throw new Error(`OAuth authorize GET failed: status=${authGetRes.status} body=${await authGetRes.text()}`);
      }
      const authHtml = await authGetRes.text();
      const csrfCookie = extractSetCookiePairs(authGetRes)[0] ?? '';
      const csrfVal = /name="csrf"\s+value="([^"]+)"/.exec(authHtml)?.[1] ?? '';
      const sealedVal = /name="sealed"\s+value="([^"]+)"/.exec(authHtml)?.[1] ?? '';

      const formParams = new URLSearchParams({
        decision: 'approve',
        csrf: csrfVal,
        sealed: sealedVal,
      });
      if (!session) {
        formParams.set('owner_token', oauthOpts.ownerToken ?? callerToken);
      }

      const cookieHeader = session ? `${csrfCookie}; ${session.cookie}` : csrfCookie;
      const authPostRes = await dispatch('/oauth/authorize', {
        method: 'POST',
        headers: {
          'content-type': 'application/x-www-form-urlencoded',
          cookie: cookieHeader,
          origin,
        },
        body: formParams.toString(),
      });
      if (authPostRes.status !== 302) {
        throw new Error(`OAuth authorize POST failed: status=${authPostRes.status} body=${await authPostRes.text()}`);
      }
      const cbLoc = new URL(authPostRes.headers.get('location'));
      const code = cbLoc.searchParams.get('code');
      if (!code) {
        throw new Error(`OAuth authorize redirect missing code: ${cbLoc.toString()}`);
      }

      const tokenBody = new URLSearchParams({
        grant_type: 'authorization_code',
        code,
        redirect_uri: redirectUri,
        client_id: clientId,
        code_verifier: verifier,
      });
      if (oauthOpts.resource) {
        tokenBody.set('resource', oauthOpts.resource);
      }

      const tokRes = await dispatch('/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: tokenBody.toString(),
      });
      if (tokRes.status !== 200) {
        throw new Error(`OAuth token exchange failed: status=${tokRes.status} body=${await tokRes.text()}`);
      }
      const tokJson = await tokRes.json();
      return {
        ...tokJson,
        accessToken: tokJson.access_token,
        refreshToken: tokJson.refresh_token,
        clientId,
        redirectUri,
        userId: session?.userId ?? 'owner',
        session,
      };
    };

    const resolveAdminSession = async (opts = {}, inline = {}) => {
      const explicitSession = opts.session ?? inline.session;
      if (explicitSession) return explicitSession;
      const cookie = opts.cookieHeader ?? opts.sessionCookie ?? inline.cookieHeader ?? inline.sessionCookie;
      const csrf = opts.csrfToken ?? inline.csrfToken;
      if (cookie && csrf !== undefined) {
        return { cookie, csrf };
      }
      if (cookie) {
        const dashRes = await dispatch('/admin', { headers: { cookie } });
        const dashHtml = await dashRes.text();
        const extractedCsrf = /const\s+CSRF\s*=\s*"([^"]+)"/.exec(dashHtml)?.[1] ?? '';
        return { cookie, csrf: extractedCsrf };
      }
      return adminLogin({ userId: opts.userId ?? inline.userId ?? 'owner' });
    };

    const adminConnectMcp = async (payload, opts = {}) => {
      const session = await resolveAdminSession(opts, payload ?? {});
      const { sessionCookie: _sc, csrfToken: _ct, cookieHeader: _ch, session: _s, ...bodyPayload } = payload ?? {};
      const res = await dispatch('/admin/api/mcp/connect', {
        method: 'POST',
        headers: {
          cookie: session.cookie,
          origin,
          'x-csrf-token': session.csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify(bodyPayload),
      });
      const parsed = await parseDispatchResponse(res);
      return { ...parsed, session };
    };

    const adminStoreApiKey = async (params = {}, opts = {}) => {
      const {
        provider,
        apiKey,
        headers,
        sessionCookie,
        csrfToken,
        cookieHeader,
        name,
        remoteUrl,
        domains,
        userId,
        session: inlineSession,
      } = params;
      const session = await resolveAdminSession(opts, {
        session: inlineSession,
        sessionCookie,
        csrfToken,
        cookieHeader,
        userId,
      });
      const res = await dispatch('/admin/api/api-keys', {
        method: 'POST',
        headers: {
          cookie: session.cookie,
          origin,
          'x-csrf-token': session.csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ provider, apiKey }),
      });
      if (res.status === 404) {
        return adminConnectMcp(
          {
            slug: provider,
            ...(name ? { name } : {}),
            remoteUrl: remoteUrl ?? (provider === 'api-data-gov' ? 'https://api.data.gov' : `https://${provider}.example.com`),
            headers: headers ?? { 'x-api-key': apiKey },
            ...(domains ? { domains } : {}),
            skipVerify: true,
          },
          { ...opts, session },
        );
      }
      const parsed = await parseDispatchResponse(res);
      return { ...parsed, session };
    };

    const adminDisconnectMcp = async (slug, opts = {}) => {
      const session = opts.session ?? (await adminLogin({ userId: opts.userId ?? 'owner' }));
      const res = await dispatch('/admin/api/mcp/disconnect', {
        method: 'POST',
        headers: {
          cookie: session.cookie,
          origin,
          'x-csrf-token': session.csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ slug }),
      });
      return parseDispatchResponse(res);
    };

    const adminOAuthMcp = async (payload, opts = {}) => {
      const session = opts.session ?? (await adminLogin({ userId: opts.userId ?? 'owner' }));
      const startRes = await dispatch('/admin/mcp/oauth/start', {
        method: 'POST',
        headers: {
          cookie: session.cookie,
          origin,
          'x-csrf-token': session.csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify(payload),
      });
      const startCookies = extractSetCookiePairs(startRes);
      const startParsed = await parseDispatchResponse(startRes);
      if (startParsed.status !== 200 || !startParsed.body?.authorizationUrl) {
        return { ...startParsed, phase: 'start', session };
      }

      const bindCookie = startCookies.find((c) => c.includes('ef_mcp_oauth_bind=')) ?? startCookies[0] ?? '';
      const authUrl = startParsed.body.authorizationUrl;
      const authUrlObj = new URL(authUrl);
      const state = authUrlObj.searchParams.get('state') ?? '';

      let code = opts.code ?? '';
      let iss = opts.iss ?? '';
      if (!code) {
        const authServerRes = await router.handle(new Request(authUrl, { method: 'GET' }));
        if (authServerRes.status >= 300 && authServerRes.status < 400) {
          const loc = new URL(authServerRes.headers.get('location'));
          code = loc.searchParams.get('code') ?? '';
          iss = loc.searchParams.get('iss') ?? '';
        } else if (authServerRes.status === 200) {
          const authJson = await authServerRes.json().catch(() => null);
          code = authJson?.code ?? '';
          iss = authJson?.iss ?? '';
        }
      }
      if (!code) {
        throw new Error(`Mock authorization endpoint at ${authUrl} did not return an authorization code`);
      }

      const cbQs = new URLSearchParams({ code, state });
      if (iss) cbQs.set('iss', iss);
      const cbRes = await dispatch(`/admin/mcp/oauth/callback?${cbQs.toString()}`, {
        method: 'GET',
        headers: {
          cookie: bindCookie ? `${session.cookie}; ${bindCookie}` : session.cookie,
          accept: 'application/json',
        },
      });
      const cbParsed = await parseDispatchResponse(cbRes);
      return {
        ...cbParsed,
        phase: 'callback',
        authorizationUrl: authUrl,
        session,
      };
    };

    const mcp = async (method, params = {}, opts = {}) => {
      const id = opts.id ?? `rpc-${++rpcSeq}`;
      const rpcBody = {
        jsonrpc: '2.0',
        id,
        method,
        ...(params !== undefined ? { params } : {}),
      };
      const hdrs = authHeaders(opts);
      hdrs.accept = 'application/json, text/event-stream';
      if (opts.protocolVersion) {
        hdrs['mcp-protocol-version'] = opts.protocolVersion;
        if (opts.protocolVersion === '2026-07-28') {
          hdrs['mcp-method'] = method;
          if (method === 'tools/call' && typeof params?.name === 'string') {
            hdrs['mcp-name'] = params.name;
          }
        }
      }
      const res = await dispatch(opts.path ?? '/mcp', {
        method: 'POST',
        headers: hdrs,
        body: JSON.stringify(rpcBody),
      });
      return parseDispatchResponse(res);
    };

    return {
      mf,
      callerToken,
      agentToken,
      mcpToken,
      vaultMasterKey,
      bindings,
      origin,
      router,
      requestLog: router.requestLog,
      fetch: dispatch,
      scrape: (payload, opts) => postJson('/v1/scrape', payload, opts),
      extract: (payload, opts) => postJson('/v1/extract', payload, opts),
      jobs: (payload, opts) => postJson('/v1/jobs', payload, opts),
      crawl: (payload, opts) => postJson('/v1/crawl', payload, opts),
      getCrawl: (id, opts) => getJson(`/v1/crawl/${encodeURIComponent(id)}`, opts),
      extractors: (category, opts) => {
        const qs = category ? `?category=${encodeURIComponent(category)}` : '';
        return getJson(`/v1/extractors${qs}`, opts);
      },
      capabilities: (opts) => getJson('/v1/capabilities', opts),
      compat: (path, payload, opts = {}) => {
        const normPath = path.startsWith('/') ? path : `/${path}`;
        return postJson(normPath, payload, opts);
      },
      searchCollection: (collectionId, queryOrPayload, opts = {}) => {
        const encId = encodeURIComponent(collectionId);
        if (opts.method === 'GET') {
          const qs = new URLSearchParams();
          const q = typeof queryOrPayload === 'string' ? queryOrPayload : (queryOrPayload?.query ?? queryOrPayload?.q ?? '');
          if (q) qs.set('q', q);
          if (opts.limit !== undefined) qs.set('limit', String(opts.limit));
          if (opts.visibility) qs.set('visibility', opts.visibility);
          return getJson(`/v1/collections/${encId}/search?${qs.toString()}`, opts);
        }
        const bodyPayload =
          typeof queryOrPayload === 'string'
            ? {
                query: queryOrPayload,
                ...(opts.limit !== undefined ? { limit: opts.limit } : {}),
                ...(opts.visibility ? { visibility: opts.visibility } : {}),
              }
            : queryOrPayload;
        return postJson(`/v1/collections/${encId}/search`, bodyPayload, opts);
      },
      mcp,
      mcpListTools: (opts = {}) => mcp('tools/list', opts.params ?? {}, opts),
      mcpCallTool: (name, args = {}, opts = {}) => mcp('tools/call', { name, arguments: args }, opts),
      mcpRegistry: (params = {}, opts = {}) => {
        const qs = new URLSearchParams();
        if (params.q !== undefined) qs.set('q', String(params.q));
        else if (params.query !== undefined) qs.set('q', String(params.query));
        if (params.remoteOnly !== undefined) qs.set('remoteOnly', String(Boolean(params.remoteOnly)));
        if (params.limit !== undefined) qs.set('limit', String(params.limit));
        const suffix = qs.toString() ? `?${qs.toString()}` : '';
        return getJson(`/v1/mcp/registry${suffix}`, opts);
      },
      mcpQuery: (payload, opts) => postJson('/v1/mcp/query', payload, opts),
      mintOAuthToken,
      adminLogin,
      adminConnectMcp,
      adminStoreApiKey,
      adminDisconnectMcp,
      adminOAuthMcp,
      connectMockAgent: async (agentOpts = {}) => {
        const agent = await connectMockAgent(mf, {
          origin,
          agentToken,
          ...agentOpts,
        });
        connectedAgents.push(agent);
        return agent;
      },
      dispose: async () => {
        if (disposed) return;
        disposed = true;
        for (const agent of connectedAgents) {
          agent.close();
        }
        await mf.dispose();
      },
    };
  } catch (err) {
    if (!disposed) {
      disposed = true;
      await mf.dispose().catch(() => undefined);
    }
    throw err;
  }
}

export async function withFreshHub(options, fn) {
  if (typeof options === 'function') {
    fn = options;
    options = {};
  }
  const hub = await createHubInstance(options);
  try {
    return await fn(hub);
  } finally {
    await hub.dispose();
  }
}
