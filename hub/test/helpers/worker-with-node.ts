/** The production Worker with the real Go node connected, for suites that run in Node.js (see with-node.ts). */
import { executeSearchCall } from '../../src/web-search';
import { connectTestNode } from './test-node.mjs';
import { type AskTestNode, connectNode } from './with-node';

export { TEST_NODE_SITE } from './with-node';

interface Connection {
  ask: (job: object) => Promise<string>;
  fetchSite: typeof fetch;
  search: (query: object) => Promise<object>;
  userAgent: unknown;
  userId: string;
}

/** One node for each environment. Its requests to sites go to the environment's `SAFE_PUBLIC_FETCH` / `SAFE_FETCH`. */
const connections = new WeakMap<object, Connection>();

function connect(env: Record<string, unknown>): Connection {
  const c = { userAgent: env.USER_AGENT, userId: 'owner' } as Connection;
  c.fetchSite = async (url, init) => {
    const stub = env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH;
    if (typeof stub !== 'function') throw new Error(`no such site in this test: ${String(url)}`);
    return (stub as typeof fetch)(url, init);
  };
  // What `/agent/relay-search` does for a connected node.
  c.search = async (query) => {
    const out = await executeSearchCall({ payload: query, env: env as never, source: 'node-search:test-node', userId: c.userId });
    const body = out.body as { ok?: unknown; results?: unknown[]; providerErrors?: unknown[] };
    return {
      status: out.status === 200 && body.ok === false ? 502 : out.status,
      results: body.results ?? [],
      failedProviders: body.providerErrors?.length ?? 0,
    };
  };
  c.ask = connectTestNode(c);
  return c;
}

const ask: AskTestNode = async (env, job) => {
  const c = connections.get(env) ?? connect(env);
  connections.set(env, c);
  if (job.relay) c.userId = job.relay.userId ?? 'owner';
  return c.ask(job);
};

const connected = connectNode(ask);
export const envWithNode = connected.envWithNode;
export default connected.worker;
