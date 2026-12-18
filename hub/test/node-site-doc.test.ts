import assert from 'node:assert/strict';
import test from 'node:test';
import { type AgentHubEngine, type HubSocketLike } from '../src/agent-hub.ts';
import { createMemoryHostWindowStore, createTestHubEngine } from './support/stores.ts';
const ASHBY = ['https://jobs.ashbyhq.com/acme', 'api.ashbyhq.com'] as const;

test('adapter feeds go to a node that can finish large ones, and to an older node when there is no other', async () => {
  const dispatch = async (nodes: Array<[string, string[]]>, siteDoc: boolean) => {
    const used: string[] = [];
    const sockets: Array<HubSocketLike & { tags: string[] }> = [];
    const engine = createTestHubEngine({
      getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
      cooldowns: { isCooledDown: () => false, setCooldown() {}, clearSite() {} },
      hostWindows: createMemoryHostWindowStore(),
    } as unknown as ConstructorParameters<typeof AgentHubEngine>[0]);
    for (const [i, [siteId, capabilities]] of nodes.entries()) {
      let attachment: unknown;
      const sock = {
        tags: [`site:${siteId}`],
        readyState: 1,
        send(raw: string) {
          const job = JSON.parse(raw) as { type?: string; jobId?: string; jobNonce?: string };
          if (job.type !== 'dispatch' || !job.jobId || !job.jobNonce) return;
          used.push(siteId);
          const results = [{ id: 'f', url: 'https://api.ashbyhq.com/x', outcome: 'ok', status: 200, body: '{}' }];
          queueMicrotask(() => engine.completeJob(job.jobId!, job.jobNonce!, siteId, JSON.stringify({ results })));
        },
        close() {},
        serializeAttachment(a: unknown) {
          attachment = a;
        },
        deserializeAttachment: () => attachment,
      } as unknown as HubSocketLike & { tags: string[] };
      sockets.push(sock);
      engine.registerAgent(sock, siteId, 'amd64', { version: '2.8.52', publicIp: `203.0.113.${i + 1}`, capabilities });
    }
    const body = { requests: [{ id: 'f', url: 'https://api.ashbyhq.com/x', kind: 'json', ...(siteDoc ? { siteDoc: { pageUrl: ASHBY[0] } } : {}) }] };
    const res = await engine.dispatchFetch(JSON.stringify(body), {}, {});
    assert.equal(res.ok, true, JSON.stringify(res));
    return used;
  };
  const older: [string, string[]] = ['site-old', ['artifacts-v1']];
  const newer: [string, string[]] = ['site-new', ['artifacts-v1', 'site-doc-v1']];
  assert.deepEqual(await dispatch([older, newer], true), ['site-new']);
  assert.deepEqual(await dispatch([newer, older], true), ['site-new']);
  assert.deepEqual(await dispatch([older], true), ['site-old']);
});
