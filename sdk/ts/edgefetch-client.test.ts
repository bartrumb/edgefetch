import assert from 'node:assert/strict';
import test from 'node:test';
import {
  EdgeFetchAuthError,
  EdgeFetchClient,
  EdgeFetchError,
  EdgeFetchRateLimitError,
  type CatalogRecordsFilter,
} from './edgefetch-client.ts';

function jsonRes(status: number, body: unknown, headers?: Record<string, string>): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: new Headers(headers),
    json: async () => body,
  } as unknown as Response;
}

test('EdgeFetchClient catalog endpoints serialize CatalogRecordsFilter and encode path IDs', async () => {
  const calls: Array<{ method: string; url: string; body?: string }> = [];
  const client = new EdgeFetchClient({
    token: 'tok-catalog',
    baseUrl: 'https://hub.example.com',
    fetchFn: (async (input, init) => {
      calls.push({
        method: init?.method ?? 'GET',
        url: String(input),
        body: typeof init?.body === 'string' ? init.body : undefined,
      });
      return jsonRes(200, { ok: true });
    }) as typeof fetch,
  });

  await client.catalog({ url: 'https://shop.example.com', maxPages: 3, sync: true });
  await client.getCatalog('cat/1?x=2');
  const filter: CatalogRecordsFilter = {
    cursor: 'cur_2',
    tag: ['sale', 'new'],
    inStockOnly: true,
    minPrice: 10,
    maxPrice: 99.5,
    query: 'shirt',
    queryFields: ['title', 'sku'],
    limit: 25,
  };
  await client.getCatalogRecords('cat/1?x=2', filter);

  assert.equal(calls.length, 3);
  assert.equal(calls[0]!.method, 'POST');
  assert.equal(calls[0]!.url, 'https://hub.example.com/v1/catalog');
  assert.deepEqual(JSON.parse(calls[0]!.body!), { url: 'https://shop.example.com', maxPages: 3, sync: true });
  assert.equal(calls[1]!.method, 'GET');
  assert.equal(calls[1]!.url, 'https://hub.example.com/v1/catalog/cat%2F1%3Fx%3D2');
  assert.equal(
    calls[2]!.url,
    'https://hub.example.com/v1/catalog/cat%2F1%3Fx%3D2/records?limit=25&cursor=cur_2&tag=sale&tag=new&inStockOnly=true&minPrice=10&maxPrice=99.5&query=shirt&queryFields=title&queryFields=sku',
  );
});

test('EdgeFetchError parses retryAfter headers/body and classifies rate-limit and auth errors', async () => {
  const rlClient = new EdgeFetchClient({
    token: 'tok',
    baseUrl: 'https://hub.example.com',
    fetchFn: (async () =>
      jsonRes(429, { error: 'rate_limited', message: 'slow down' }, { 'retry-after': '42' })) as typeof fetch,
  });
  await assert.rejects(
    () => rlClient.capabilities(),
    (err: unknown) =>
      err instanceof EdgeFetchRateLimitError &&
      err instanceof EdgeFetchError &&
      err.status === 429 &&
      err.code === 'rate_limited' &&
      err.retryAfter === 42 &&
      err.retryable === true,
  );

  const authClient = new EdgeFetchClient({
    token: 'tok',
    baseUrl: 'https://hub.example.com',
    fetchFn: (async () =>
      jsonRes(403, { error: 'forbidden', message: 'denied', retryAfterMs: 4500 })) as typeof fetch,
  });
  await assert.rejects(
    () => authClient.capabilities(),
    (err: unknown) =>
      err instanceof EdgeFetchAuthError &&
      err instanceof EdgeFetchError &&
      err.status === 403 &&
      err.retryAfter === 5 &&
      err.retryable === false,
  );
});

test('EdgeFetchClient validates baseUrl, rejects non-JSON 200, guards hosts(limit), and sets default timeout signal', async () => {
  assert.throws(
    () => new EdgeFetchClient({ token: 'tok', baseUrl: 'https://user:pass@hub.example.com' }),
    /credentials/i,
  );
  assert.throws(
    () => new EdgeFetchClient({ token: 'tok', baseUrl: 'https://hub.example.com?x=1' }),
    /query strings and fragments/i,
  );
  assert.throws(
    () => new EdgeFetchClient({ token: 'tok', baseUrl: 'https://hub.example.com#frag' }),
    /query strings and fragments/i,
  );

  // Non-JSON 200 throws EdgeFetchError without failing over to standby.
  let nonJsonCalls = 0;
  const nonJsonClient = new EdgeFetchClient({
    token: 'tok',
    baseUrls: ['https://primary.example.com', 'https://standby.example.com'],
    fetchFn: (async () => {
      nonJsonCalls++;
      return new Response('<html>login page</html>', {
        status: 200,
        headers: { 'content-type': 'text/html' },
      });
    }) as typeof fetch,
  });
  await assert.rejects(
    () => nonJsonClient.scrape({ url: 'https://example.com' }),
    (err: unknown) =>
      err instanceof EdgeFetchError &&
      err.status === 200 &&
      err.code === 'invalid_json_response' &&
      err.retryable === false,
  );
  assert.equal(nonJsonCalls, 1);

  // hosts() guards non-finite limits and requestJson attaches a default AbortSignal timeout.
  const seenUrls: string[] = [];
  const seenSignals: Array<AbortSignal | null | undefined> = [];
  const client = new EdgeFetchClient({
    token: 'tok',
    baseUrl: 'https://hub.example.com',
    fetchFn: (async (input, init) => {
      seenUrls.push(String(input));
      seenSignals.push(init?.signal);
      return jsonRes(200, { ok: true, hosts: [] });
    }) as typeof fetch,
  });

  await client.hosts(Number.NaN);
  await client.hosts(Number.POSITIVE_INFINITY);
  const callerController = new AbortController();
  await client.capabilities({ signal: callerController.signal });
  await client.readArtifact('sha/1', 10, 20, 'raw');
  await client.readArtifact('sha/1', 0, 50, 'markdown');

  assert.equal(seenUrls[0], 'https://hub.example.com/v1/hosts?limit=100');
  assert.equal(seenUrls[1], 'https://hub.example.com/v1/hosts?limit=100');
  assert.equal(seenUrls[3], 'https://hub.example.com/v1/artifacts/sha%2F1?content=raw&format=json&offset=10&limit=20');
  assert.equal(seenUrls[4], 'https://hub.example.com/v1/artifacts/sha%2F1?format=markdown&offset=0&limit=50');
  assert.ok(seenSignals[0] instanceof AbortSignal, 'default request should attach AbortSignal timeout');
  assert.equal(seenSignals[2], callerController.signal, 'caller-supplied signal should be forwarded');
});
