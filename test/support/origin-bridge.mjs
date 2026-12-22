import { createHash, randomBytes } from 'node:crypto';
import http from 'node:http';
import { gunzipSync } from 'node:zlib';
import { serveCapturedFixture } from './captured-fixtures.mjs';

function encodeWsFrame(payloadBuf, opcode = 0x1, mask = false) {
  const len = payloadBuf.length;
  let header;
  if (len < 126) {
    header = Buffer.alloc(2);
    header[0] = 0x80 | opcode;
    header[1] = (mask ? 0x80 : 0) | len;
  } else if (len < 65536) {
    header = Buffer.alloc(4);
    header[0] = 0x80 | opcode;
    header[1] = (mask ? 0x80 : 0) | 126;
    header.writeUInt16BE(len, 2);
  } else {
    header = Buffer.alloc(10);
    header[0] = 0x80 | opcode;
    header[1] = (mask ? 0x80 : 0) | 127;
    header.writeBigUInt64BE(BigInt(len), 2);
  }
  if (!mask) return Buffer.concat([header, payloadBuf]);
  const maskKey = randomBytes(4);
  const masked = Buffer.alloc(len);
  for (let i = 0; i < len; i++) masked[i] = payloadBuf[i] ^ maskKey[i & 3];
  return Buffer.concat([header, maskKey, masked]);
}

function attachWsFrameDecoder(socket, initialHead, onFrame) {
  let buf = initialHead && initialHead.length ? Buffer.from(initialHead) : Buffer.alloc(0);
  const drain = () => {
    while (buf.length >= 2) {
      const opcode = buf[0] & 0x0f;
      const isMasked = (buf[1] & 0x80) !== 0;
      let len = buf[1] & 0x7f;
      let off = 2;
      if (len === 126) {
        if (buf.length < 4) return;
        len = buf.readUInt16BE(2);
        off = 4;
      } else if (len === 127) {
        if (buf.length < 10) return;
        len = Number(buf.readBigUInt64BE(2));
        off = 10;
      }
      const maskLen = isMasked ? 4 : 0;
      if (buf.length < off + maskLen + len) return;
      let payload = buf.subarray(off + maskLen, off + maskLen + len);
      if (isMasked) {
        const maskKey = buf.subarray(off, off + 4);
        const unmasked = Buffer.alloc(len);
        for (let i = 0; i < len; i++) unmasked[i] = payload[i] ^ maskKey[i & 3];
        payload = unmasked;
      }
      buf = buf.subarray(off + maskLen + len);
      onFrame(opcode, payload);
    }
  };
  socket.on('data', (chunk) => {
    buf = Buffer.concat([buf, chunk]);
    drain();
  });
  drain();
}

/**
 * Starts an HTTP server bound to an isolated loopback address (`127.0.0.<index>`).
 * Because Go's crawler keys robots.txt and host pacing state by hostname without port,
 * separate loopback addresses prevent policy/robots state from leaking between test origins.
 */
export async function listenIsolatedLoopbackServer(handler, loopbackIndex = 1) {
  const preferredHost = loopbackIndex >= 1 && loopbackIndex <= 254 ? `127.0.0.${loopbackIndex}` : '127.0.0.1';
  const tryListen = (host) =>
    new Promise((resolve, reject) => {
      const server = http.createServer(handler);
      const onErr = (err) => reject(err);
      server.once('error', onErr);
      server.listen(0, host, () => {
        server.removeListener('error', onErr);
        const addr = server.address();
        const port = typeof addr === 'object' && addr ? addr.port : 0;
        resolve({
          server,
          host,
          port,
          url: `http://${host}:${port}`,
          close: () => new Promise((done) => server.close(() => done())),
        });
      });
    });

  try {
    return await tryListen(preferredHost);
  } catch (err) {
    if (err && err.code === 'EADDRNOTAVAIL' && preferredHost !== '127.0.0.1') {
      return await tryListen(loopbackIndex === 2 ? 'localhost' : '127.0.0.1');
    }
    throw err;
  }
}

/**
 * Serves real captured site fixtures over local HTTP for a connected Go `--mode=agent --allow-private`.
 */
export async function startCapturedSiteOrigin({
  routes = {},
  defaultFixture = null,
  loopbackIndex = 1,
  enableConditionalEtag = false,
  etagValue = '"captured-etag-v1"',
  robotsTxt = 'User-agent: *\nAllow: /\n',
} = {}) {
  const recorded = [];
  const srv = await listenIsolatedLoopbackServer((req, res) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', async () => {
      const bodyText = Buffer.concat(chunks).toString('utf8');
      const rawUrl = req.url || '/';
      const parsed = new URL(rawUrl, 'http://127.0.0.1');
      recorded.push({
        method: req.method || 'GET',
        url: rawUrl,
        pathname: parsed.pathname,
        search: parsed.search,
        headers: { ...req.headers },
        bodyText,
      });

      const exactEntry = Object.prototype.hasOwnProperty.call(routes, rawUrl)
        ? routes[rawUrl]
        : Object.prototype.hasOwnProperty.call(routes, parsed.pathname)
          ? routes[parsed.pathname]
          : null;

      if (typeof exactEntry === 'function') {
        await exactEntry(req, res, { parsed, bodyText, recorded });
        return;
      }

      const fixture = exactEntry || (parsed.pathname === '/robots.txt' || parsed.pathname === '/sitemap.xml' || parsed.pathname === '/llms.txt' ? null : defaultFixture);

      if (parsed.pathname === '/robots.txt' && !exactEntry) {
        if (robotsTxt === null) {
          res.writeHead(404, { 'content-type': 'text/plain' });
          res.end('not found');
          return;
        }
        res.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' });
        res.end(robotsTxt);
        return;
      }

      if (!fixture) {
        res.writeHead(404, { 'content-type': 'text/plain; charset=utf-8' });
        res.end('not found');
        return;
      }

      if (enableConditionalEtag) {
        const activeEtag = fixture.headers.etag || etagValue;
        const inm = String(req.headers['if-none-match'] || '').trim();
        if (inm && activeEtag && inm === activeEtag) {
          res.writeHead(304, { etag: activeEtag });
          res.end();
          return;
        }
        serveCapturedFixture(res, fixture, { etag: activeEtag });
        return;
      }

      serveCapturedFixture(res, fixture);
    });
  }, loopbackIndex);

  return {
    ...srv,
    recorded,
    clearRecorded() {
      recorded.length = 0;
    },
  };
}

/**
 * Transparent WebSocket/HTTP bridge sitting between a real Go `--mode=hub` and a real Go
 * `--mode=agent --allow-private`. Rewrites dispatched public hostnames to their local
 * captured-fixture HTTP origins and restores `url`/`finalUrl` on `/agent/reply`.
 */
export async function startAgentLocalOriginBridge({ hubPort, hostToLocalOrigin = {} }) {
  const normalizedHostMap = new Map();
  const localOriginToPublic = new Map();
  for (const [hostname, localOrigin] of Object.entries(hostToLocalOrigin)) {
    const lcHost = hostname.toLowerCase();
    const localBase = new URL(localOrigin);
    normalizedHostMap.set(lcHost, localBase.origin);
    if (!localOriginToPublic.has(localBase.origin)) {
      localOriginToPublic.set(localBase.origin, `https://${lcHost}`);
    }
  }

  const reverseUrlMap = new Map();
  const dispatches = [];

  function rewriteOutboundUrl(rawUrl) {
    if (typeof rawUrl !== 'string') return rawUrl;
    let parsed;
    try {
      parsed = new URL(rawUrl);
    } catch {
      return rawUrl;
    }
    const targetOrigin = normalizedHostMap.get(parsed.hostname.toLowerCase());
    if (!targetOrigin) return rawUrl;
    const rewritten = `${targetOrigin}${parsed.pathname}${parsed.search}${parsed.hash}`;
    reverseUrlMap.set(`${targetOrigin}${parsed.pathname}${parsed.search}`, `${parsed.origin}${parsed.pathname}${parsed.search}`);
    reverseUrlMap.set(targetOrigin, parsed.origin);
    return rewritten;
  }

  function restoreInboundUrl(rawUrl) {
    if (typeof rawUrl !== 'string') return rawUrl;
    if (reverseUrlMap.has(rawUrl)) return reverseUrlMap.get(rawUrl);
    for (const [localPrefix, publicPrefix] of reverseUrlMap.entries()) {
      if ((localPrefix.startsWith('http://127.') || localPrefix.startsWith('http://localhost:')) && rawUrl.startsWith(`${localPrefix}/`)) {
        return `${publicPrefix}${rawUrl.slice(localPrefix.length)}`;
      }
      if (rawUrl === localPrefix) {
        return publicPrefix;
      }
    }
    for (const [localPrefix, publicPrefix] of localOriginToPublic.entries()) {
      if (rawUrl.startsWith(`${localPrefix}/`)) {
        return `${publicPrefix}${rawUrl.slice(localPrefix.length)}`;
      }
      if (rawUrl === localPrefix) {
        return publicPrefix;
      }
    }
    return rawUrl;
  }

  const openSockets = new Set();

  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      let bodyBuf = Buffer.concat(chunks);
      const fwdHeaders = { ...req.headers, host: `127.0.0.1:${hubPort}` };

      if (req.method === 'POST' && (req.url || '').startsWith('/agent/reply')) {
        try {
          const isGz = (req.headers['content-encoding'] || '').toLowerCase().includes('gzip');
          const rawJsonBuf = isGz ? gunzipSync(bodyBuf) : bodyBuf;
          const parsed = JSON.parse(rawJsonBuf.toString('utf8'));
          if (Array.isArray(parsed?.results)) {
            for (const item of parsed.results) {
              if (item && typeof item === 'object') {
                if (typeof item.url === 'string') item.url = restoreInboundUrl(item.url);
                if (typeof item.finalUrl === 'string') item.finalUrl = restoreInboundUrl(item.finalUrl);
              }
            }
            bodyBuf = Buffer.from(JSON.stringify(parsed), 'utf8');
            delete fwdHeaders['content-encoding'];
          }
        } catch {
          // Forward raw bytes if non-JSON
        }
      }

      fwdHeaders['content-length'] = String(bodyBuf.byteLength);
      const proxyReq = http.request(
        {
          host: '127.0.0.1',
          port: hubPort,
          method: req.method,
          path: req.url,
          headers: fwdHeaders,
        },
        (proxyRes) => {
          res.writeHead(proxyRes.statusCode || 502, proxyRes.headers);
          proxyRes.pipe(res);
        },
      );
      proxyReq.on('error', (err) => {
        if (!res.headersSent) {
          res.writeHead(502, { 'content-type': 'application/json' });
          res.end(JSON.stringify({ error: 'bridge_error', message: err.message }));
        }
      });
      if (bodyBuf.byteLength > 0) proxyReq.write(bodyBuf);
      proxyReq.end();
    });
  });

  server.on('upgrade', (req, agentSock, agentHead) => {
    agentSock.on('error', () => undefined);
    const secKey = req.headers['sec-websocket-key'];
    if (!secKey) {
      agentSock.destroy();
      return;
    }
    const acceptVal = createHash('sha1')
      .update(`${secKey}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`)
      .digest('base64');

    const upstreamHeaders = {
      Connection: 'Upgrade',
      Upgrade: 'websocket',
      'Sec-WebSocket-Key': randomBytes(16).toString('base64'),
      'Sec-WebSocket-Version': '13',
    };
    for (const [k, v] of Object.entries(req.headers)) {
      const lower = k.toLowerCase();
      if (lower === 'authorization' || lower.startsWith('x-agent-') || lower === 'user-agent' || lower === 'sec-websocket-protocol') {
        upstreamHeaders[k] = v;
      }
    }

    const upReq = http.request({
      host: '127.0.0.1',
      port: hubPort,
      path: req.url || '/agent/ws',
      method: 'GET',
      headers: upstreamHeaders,
    });
    upReq.on('error', () => agentSock.destroy());
    upReq.on('response', (res) => {
      agentSock.write(`HTTP/1.1 ${res.statusCode || 401} Unauthorized\r\nConnection: close\r\n\r\n`);
      agentSock.destroy();
    });
    upReq.on('upgrade', (upRes, hubSock, hubHead) => {
      hubSock.on('error', () => undefined);
      openSockets.add(agentSock);
      openSockets.add(hubSock);

      const subProto = upRes.headers['sec-websocket-protocol'];
      const respLines = [
        'HTTP/1.1 101 Switching Protocols',
        'Upgrade: websocket',
        'Connection: Upgrade',
        `Sec-WebSocket-Accept: ${acceptVal}`,
      ];
      if (subProto) respLines.push(`Sec-WebSocket-Protocol: ${subProto}`);
      respLines.push('', '');
      agentSock.write(respLines.join('\r\n'));

      const closeBoth = () => {
        openSockets.delete(agentSock);
        openSockets.delete(hubSock);
        agentSock.destroy();
        hubSock.destroy();
      };
      agentSock.on('close', closeBoth);
      hubSock.on('close', closeBoth);

      attachWsFrameDecoder(agentSock, agentHead, (opcode, payload) => {
        if (opcode === 0x8) {
          closeBoth();
          return;
        }
        if (opcode === 0x9) {
          agentSock.write(encodeWsFrame(payload, 0x0a, false));
          return;
        }
        hubSock.write(encodeWsFrame(payload, opcode, true));
      });

      attachWsFrameDecoder(hubSock, hubHead, (opcode, payload) => {
        if (opcode === 0x8) {
          closeBoth();
          return;
        }
        if (opcode === 0x9) {
          hubSock.write(encodeWsFrame(payload, 0x0a, true));
          return;
        }
        if (opcode === 0x1) {
          try {
            const msg = JSON.parse(payload.toString('utf8'));
            if (msg && msg.type === 'dispatch' && Array.isArray(msg.call?.requests)) {
              dispatches.push(msg);
              for (const r of msg.call.requests) {
                if (r && typeof r.url === 'string') r.url = rewriteOutboundUrl(r.url);
              }
              agentSock.write(encodeWsFrame(Buffer.from(JSON.stringify(msg), 'utf8'), 0x1, false));
              return;
            }
          } catch {
            // forward untouched
          }
        }
        agentSock.write(encodeWsFrame(payload, opcode, false));
      });
    });
    upReq.end();
  });

  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  const addr = server.address();
  const port = typeof addr === 'object' && addr ? addr.port : 0;

  return {
    port,
    url: `http://127.0.0.1:${port}`,
    dispatches,
    async close() {
      for (const s of openSockets) {
        try { s.destroy(); } catch {}
      }
      openSockets.clear();
      await new Promise((resolve) => server.close(() => resolve()));
    },
  };
}

/** Dedicated HTTP 402 Payment Required (x402) protocol server. */
export async function startHttp402PaymentRequiredServer({
  loopbackIndex = 1,
  terms = {
    x402Version: 1,
    scheme: 'exact',
    network: 'base',
    asset: 'USDC',
    amount: '1000000',
    maxAmountRequired: '1000000',
    payTo: '0x000000000000000000000000000000000000dead',
    description: 'Premium research dossier',
  },
  wwwAuthenticate = 'x402 currency="USD" price="1.00 USD"',
} = {}) {
  const recorded = [];
  const termsB64 = Buffer.from(JSON.stringify(terms), 'utf8').toString('base64');
  const srv = await listenIsolatedLoopbackServer((req, res) => {
    req.resume();
    req.on('end', () => {
      const rawUrl = req.url || '/';
      recorded.push({ method: req.method || 'GET', url: rawUrl, headers: { ...req.headers } });
      if (rawUrl.startsWith('/robots.txt')) {
        res.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' });
        res.end('User-agent: *\nAllow: /\n');
        return;
      }
      res.writeHead(402, {
        'content-type': 'application/json; charset=utf-8',
        'payment-required': termsB64,
        'www-authenticate': wwwAuthenticate,
      });
      res.end(JSON.stringify({ error: 'payment_required', message: 'x402 payment required' }));
    });
  }, loopbackIndex);
  return { ...srv, recorded };
}

/** Dedicated `Content-Signal: ai-input=no` policy-refusal robots.txt server. */
export async function startContentSignalAiInputNoServer({
  loopbackIndex = 2,
  signalLine = 'Content-Signal: search=yes, ai-input=no, ai-train=no',
} = {}) {
  const recorded = [];
  const srv = await listenIsolatedLoopbackServer((req, res) => {
    req.resume();
    req.on('end', () => {
      const rawUrl = req.url || '/';
      recorded.push({ method: req.method || 'GET', url: rawUrl, headers: { ...req.headers } });
      if (rawUrl.startsWith('/robots.txt')) {
        res.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' });
        res.end(`User-agent: *\n${signalLine}\nAllow: /\n`);
        return;
      }
      res.writeHead(451, { 'content-type': 'text/plain; charset=utf-8' });
      res.end('Disallowed by Content-Signal: ai-input=no');
    });
  }, loopbackIndex);
  return { ...srv, recorded };
}

/**
 * Protocol signature-capture server recording inbound RFC 9421 headers while serving a
 * real captured HTML fixture.
 */
export async function startRfc9421SignatureCaptureServer({ fixture, loopbackIndex = 1 }) {
  return startCapturedSiteOrigin({
    defaultFixture: fixture,
    loopbackIndex,
  });
}

/**
 * Dedicated plaintext `http://127.0.0.1` target used to verify that `internal/browser`'s
 * SSRF egress proxy refuses non-HTTPS targets with HTTP 403.
 */
export async function startPlaintextHttpSsrfRefusalTarget({ loopbackIndex = 1 } = {}) {
  const recorded = [];
  const srv = await listenIsolatedLoopbackServer((req, res) => {
    req.resume();
    req.on('end', () => {
      recorded.push({ method: req.method || 'GET', url: req.url || '/', headers: { ...req.headers } });
      res.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' });
      res.end('plaintext http loopback target');
    });
  }, loopbackIndex);
  return { ...srv, recorded };
}

/**
 * Dedicated private-loopback SSRF refusal target verifying that `--mode=agent` without
 * `--allow-private` refuses loopback fetches.
 */
export async function startPrivateLoopbackSsrfRefusalTarget({ fixture, loopbackIndex = 1 }) {
  return startCapturedSiteOrigin({
    defaultFixture: fixture,
    loopbackIndex,
  });
}

/**
 * Dedicated hostile twin API server returning HTTP 500 with malformed JSON on the twin API
 * path while serving a real captured HTML fallback page on the canonical page path.
 */
export async function startHostileMalformedJsonTwinOrigin({
  apiPathPrefix = '/api/v1/gems/',
  fallbackHtmlFixture,
  loopbackIndex = 1,
}) {
  const recorded = [];
  const srv = await listenIsolatedLoopbackServer((req, res) => {
    req.resume();
    req.on('end', () => {
      const rawUrl = req.url || '/';
      const parsed = new URL(rawUrl, 'http://127.0.0.1');
      recorded.push({ method: req.method || 'GET', url: rawUrl, pathname: parsed.pathname });
      if (parsed.pathname === '/robots.txt') {
        res.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' });
        res.end('User-agent: *\nAllow: /\n');
        return;
      }
      if (parsed.pathname.startsWith(apiPathPrefix)) {
        res.writeHead(500, { 'content-type': 'application/json; charset=utf-8' });
        res.end('{not-valid-json');
        return;
      }
      serveCapturedFixture(res, fallbackHtmlFixture);
    });
  }, loopbackIndex);
  return { ...srv, recorded };
}

/**
 * Explicitly named OpenAI-compatible wire-protocol server driving deterministic tool_calls
 * and final responses for offline CI `/v1/agent` span/redaction verification (0 skips).
 */
export async function startScriptedOpenAiToolProtocolServer(turns) {
  let callCount = 0;
  const requests = [];
  const srv = await listenIsolatedLoopbackServer((req, res) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      callCount++;
      const bodyText = Buffer.concat(chunks).toString('utf8');
      requests.push({ method: req.method, url: req.url, headers: { ...req.headers }, bodyText });
      const idx = Math.min(callCount - 1, turns.length - 1);
      const reply = typeof turns[idx] === 'function' ? turns[idx](callCount, bodyText) : turns[idx];
      res.writeHead(200, { 'content-type': 'application/json; charset=utf-8' });
      res.end(JSON.stringify(reply));
    });
  }, 1);
  return { ...srv, requests, getCallCount: () => callCount };
}

/** Explicitly named SearXNG JSON wire-protocol server for offline CI `/v1/search` span tests. */
export async function startSearxngSearchProtocolServer(results) {
  const requests = [];
  const srv = await listenIsolatedLoopbackServer((req, res) => {
    req.resume();
    req.on('end', () => {
      requests.push({ method: req.method, url: req.url });
      res.writeHead(200, { 'content-type': 'application/json; charset=utf-8' });
      res.end(JSON.stringify({ results }));
    });
  }, 1);
  return { ...srv, requests };
}

/** Explicitly named Crawl4AI `/crawl` wire-protocol server for offline CI `spaFallback` span tests. */
export async function startCrawl4aiRendererProtocolServer(results) {
  const requests = [];
  const srv = await listenIsolatedLoopbackServer((req, res) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      requests.push({ method: req.method, url: req.url, bodyText: Buffer.concat(chunks).toString('utf8') });
      res.writeHead(200, { 'content-type': 'application/json; charset=utf-8' });
      res.end(JSON.stringify({ success: true, results }));
    });
  }, 1);
  return { ...srv, requests };
}

/**
 * Browser-session protocol harness pinned exclusively to `/v1/interact` session-pinning and
 * OTLP `session_hash` tests. Throws immediately if ever dispatched a non-interact page fetch,
 * ensuring normal page scrapes always execute through a real connected Go agent.
 */
export async function connectBrowserSessionProtocolNode({
  port,
  agentToken,
  callerToken = '',
  siteId = 'browser-session-proto',
  sessionPrefix = 'efsess_proto',
}) {
  const wsUrl = `ws://127.0.0.1:${port}/agent/ws?site=${encodeURIComponent(siteId)}`;
  const subprotocols = ['edgefetch-agent', `edgefetch-v1.${Buffer.from(agentToken).toString('base64url')}`];
  const ws = new globalThis.WebSocket(wsUrl, subprotocols);
  const dispatches = [];
  const baseUrl = `http://127.0.0.1:${port}`;
  const sessionUrls = new Map();
  let helloReceived = false;
  let seq = 0;

  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`Browser-session protocol node hello timeout for ${siteId}`)), 5000);
    ws.addEventListener('error', (ev) => {
      clearTimeout(timer);
      reject(new Error(`Browser-session protocol WS error: ${ev?.message || 'unknown'}`));
    });
    ws.addEventListener('open', () => {
      ws.send(
        JSON.stringify({
          type: 'agent_hello',
          version: '2.9.4',
          arch: 'amd64',
          goVersion: 'go1.27.5',
          capabilities: ['browser-v1'],
        }),
      );
    });
    ws.addEventListener('message', async (ev) => {
      const msg = JSON.parse(String(ev.data));
      if (msg.type === 'hello') {
        if (!helloReceived) {
          helloReceived = true;
          clearTimeout(timer);
          resolve();
        }
        return;
      }
      if (msg.type !== 'dispatch') return;
      dispatches.push(msg);

      const reqList = Array.isArray(msg.call?.requests) ? msg.call.requests : [];
      const results = [];
      for (const reqItem of reqList) {
        if (!reqItem.interact) {
          throw new Error(`Browser-session protocol node received non-interact request: ${JSON.stringify(reqItem)}`);
        }
        const sid = reqItem.interact.sessionId || `${sessionPrefix}_${++seq}`;
        if (reqItem.url) {
          sessionUrls.set(sid, reqItem.url);
        }
        const effectiveUrl = reqItem.url || sessionUrls.get(sid) || '';
        if (reqItem.interact.closeSession) {
          sessionUrls.delete(sid);
        }
        results.push({
          id: reqItem.id,
          url: reqItem.url,
          ...(effectiveUrl ? { finalUrl: effectiveUrl } : {}),
          kind: reqItem.kind || 'interact',
          status: 200,
          outcome: 'ok',
          contentType: 'text/html; charset=utf-8',
          body: '<html><body><main><h1>Browser Session Protocol Step</h1></main></body></html>',
          markdown: '# Browser Session Protocol Step',
          sessionId: sid,
          rendered: true,
        });
      }

      try {
        await fetch(`${baseUrl}/agent/reply`, {
          method: 'POST',
          headers: {
            authorization: `Bearer ${agentToken}`,
            'x-agent-site': siteId,
            'x-job-id': msg.jobId,
            'x-job-nonce': msg.jobNonce,
            'content-type': 'application/json',
          },
          body: JSON.stringify({ results }),
        });
      } catch {
        // ignore if closed during teardown
      }
    });
  });

  // Wait until the hub has processed `agent_hello` and registered `browser-v1` capability for `siteId`.
  const regDeadline = performance.now() + 5000;
  let registered = false;
  while (performance.now() < regDeadline) {
    try {
      const res = await fetch(`${baseUrl}/agents`, {
        headers: callerToken ? { authorization: `Bearer ${callerToken}` } : {},
      });
      if (res.ok) {
        const json = await res.json();
        if (
          Array.isArray(json.agents) &&
          json.agents.some(
            (a) => a.siteId === siteId && Array.isArray(a.capabilities) && a.capabilities.includes('browser-v1'),
          )
        ) {
          registered = true;
          break;
        }
      }
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 25));
  }
  if (!registered) {
    try { ws.close(1000, 'registration_timeout'); } catch {}
    throw new Error(`Browser-session protocol node ${siteId} did not register browser-v1 capability within timeout`);
  }

  return {
    ws,
    siteId,
    dispatches,
    async close() {
      if (ws.readyState === globalThis.WebSocket.OPEN || ws.readyState === globalThis.WebSocket.CONNECTING) {
        await new Promise((resolve) => {
          const t = setTimeout(resolve, 1000);
          ws.addEventListener(
            'close',
            () => {
              clearTimeout(t);
              resolve();
            },
            { once: true },
          );
          ws.close(1000, 'test_done');
        });
      }
    },
  };
}
