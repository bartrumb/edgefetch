import assert from 'node:assert/strict';
import test from 'node:test';
import type { HubSocketLike } from '../src/agent-hub.ts';
import { createMemoryCooldownStore, createTestHubEngine } from './support/stores.ts';

test('an API call that timed out is not sent to another node, and other failures are', async () => {
  const { isAdapterSourceTimeout } = await import('../src/fetch-dispatch.ts');
  
  assert.equal(isAdapterSourceTimeout({ id: 'twin-pmc-europepmc' }, 'context deadline exceeded'), true);
  // Production: a node's per-request timer on a site feed comes back as "context canceled" (nodes up to 2.8.63).
  assert.equal(isAdapterSourceTimeout({ id: 'twin-pubmed-europepmc' }, 'context canceled'), true);
  assert.equal(isAdapterSourceTimeout({ id: 'twin-pubmed-europepmc' }, 'Get "https://www.ebi.ac.uk/x": context canceled'), true);
  assert.equal(isAdapterSourceTimeout({ id: 'twin-x' }, 'context deadline exceeded (no answer within the 30s request timeout)'), true);
  assert.equal(isAdapterSourceTimeout({ id: 'scrape-1' }, 'context canceled'), false);
  assert.equal(isAdapterSourceTimeout({ id: 'twin-x' }, 'Get "https://a.example/": net/http: request canceled (Client.Timeout exceeded)'), true);
  assert.equal(isAdapterSourceTimeout({ id: 'twin-x' }, 'connection reset'), false);
  assert.equal(isAdapterSourceTimeout({ id: 'scrape-1' }, 'context deadline exceeded'), false);

  let now = 1_700_000_000_000;
  let n = 0;
  const sockets: HubSocketLike[] = [];
  const engine = createTestHubEngine({ getSockets: () => sockets, cooldowns: createMemoryCooldownStore(), now: () => now, uuid: () => `s6-${++n}` });
  const jobsBySite: Record<string, number> = { first: 0, second: 0 };
  let firstProblem = 'context deadline exceeded';
  const makeWs = (site: string) => {
    let att: unknown;
    return {
      send(msg: string) {
        const frame = JSON.parse(msg) as Record<string, unknown>;
        if (!frame.jobId) return;
        jobsBySite[site]++;
        queueMicrotask(() => {
          const result = site === 'first' ? { status: 0, outcome: 'error', problem: firstProblem } : { status: 200, outcome: 'ok' };
          engine.completeJob(String(frame.jobId), String(frame.jobNonce), site, JSON.stringify({ results: [result] }));
        });
      },
      close() {},
      serializeAttachment(v: unknown) {
        att = v;
      },
      deserializeAttachment() {
        return att;
      },
    };
  };
  const wsFirst = makeWs('first') as unknown as HubSocketLike;
  const wsSecond = makeWs('second') as unknown as HubSocketLike;
  engine.registerAgent(wsFirst, 'first', 'amd64', { publicIp: '198.51.100.61' });
  now += 10;
  engine.registerAgent(wsSecond, 'second', 'amd64', { publicIp: '198.51.100.62' });
  sockets.push(wsFirst, wsSecond);
  const makeFirstLru = () => {
    wsFirst.serializeAttachment({ ...(wsFirst.deserializeAttachment() as object), lastJobAt: 0 });
    wsSecond.serializeAttachment({ ...(wsSecond.deserializeAttachment() as object), lastJobAt: now + 50 });
  };

  makeFirstLru();
  const twinOut = await engine.dispatchFetch(JSON.stringify({ maxSeconds: 45, requests: [{ id: 'twin-pmc-europepmc', url: 'https://www.ebi.ac.uk/europepmc/webservices/rest/PMC1/fullTextXML', kind: 'text' }] }));
  assert.deepEqual(jobsBySite, { first: 1, second: 0 });
  assert.match(twinOut.bodyText, /context deadline exceeded/);

  // A page request that timed out, and a twin that failed for another reason, still move to the other node.
  makeFirstLru();
  await engine.dispatchFetch(JSON.stringify({ maxSeconds: 45, requests: [{ id: 'scrape-1', url: 'https://slow-page.example/' }] }));
  assert.deepEqual(jobsBySite, { first: 2, second: 1 });
  makeFirstLru();
  firstProblem = 'connection reset';
  await engine.dispatchFetch(JSON.stringify({ maxSeconds: 45, requests: [{ id: 'twin-x', url: 'https://api.example/x.json', kind: 'json' }] }));
  assert.deepEqual(jobsBySite, { first: 3, second: 2 });
});
