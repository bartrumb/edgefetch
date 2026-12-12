/**
 * The production Worker with a test node connected.
 *
 * Suites that check extraction, caching or storage need pages to come from somewhere, and the hub only gets pages from
 * nodes. This wrapper leaves the Worker and the coordinator as they are and answers a dispatch with `fakeNodeFetch`
 * (over the environment's stubbed `SAFE_PUBLIC_FETCH` / `SAFE_FETCH`) when no node is connected. Suites about routing,
 * errors or a missing node must import `src/index` directly.
 */
import worker from '../../src/index';
import type { AgentDispatchResult } from '../../src/agent-hub';
import { fakeNodeFetch } from './fake-node';

export const TEST_NODE_SITE = 'test-node';

type AnyEnv = Record<string, unknown>;
type Namespace = { idFromName(name: string): unknown; get(id: unknown): Record<string, unknown> };

const envs = new WeakMap<object, AnyEnv>();
const namespaces = new WeakMap<object, Namespace>();

async function answerAsNode(env: AnyEnv, body: string, trace: Record<string, string>, bypass?: string[]): Promise<AgentDispatchResult> {
  const fetchFn = (env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH) as typeof fetch | undefined;
  const ua = typeof env.USER_AGENT === 'string' && env.USER_AGENT.trim() ? env.USER_AGENT.trim() : 'EdgeFetch/2.7 (bot@edgefetch.dev)';
  const res = await fakeNodeFetch(body, ua, '', {
    trace,
    ...(bypass ? { bypassAllowlist: bypass } : {}),
    ...(fetchFn ? { fetchFn } : {}),
  });
  const text = await res.text();
  if (res.status === 200) {
    return { ok: true, siteId: TEST_NODE_SITE, bodyText: text } as unknown as AgentDispatchResult;
  }
  const err = JSON.parse(text) as { error?: string; message?: string };
  return { ok: false, status: res.status, error: err.error ?? 'node_error', message: err.message ?? '' } as AgentDispatchResult;
}

function wrapNamespace(env: AnyEnv, real: Namespace | undefined): Namespace {
  const key = (real ?? env) as object;
  const hit = namespaces.get(key);
  if (hit) return hit;
  const wrapped: Namespace = {
    idFromName: (name) => (real ? real.idFromName(name) : name),
    get: (id) => {
      const stub = real ? real.get(id) : {};
      return new Proxy(stub, {
        get(target, prop) {
          const value = Reflect.get(target, prop, target) as unknown;
          // Call through the stub: a workerd RPC method is itself a proxy, so `.bind` / `.call` would be sent as RPC calls.
          const method = (...args: unknown[]) => (target[prop as string] as (...a: unknown[]) => unknown)(...args);
          if (prop !== 'dispatchFetch') return typeof value === 'function' ? method : value;
          return async (body: string, trace: Record<string, string>, site?: string, policy?: unknown, bypass?: string[]) => {
            if (typeof value === 'function') {
              const out = (await method(body, trace, site, policy, bypass)) as AgentDispatchResult;
              if (out.ok || out.error !== 'no_agents') return out;
            }
            return answerAsNode(env, body, trace, bypass);
          };
        },
      });
    },
  };
  namespaces.set(key, wrapped);
  return wrapped;
}

export function envWithNode<T extends object>(env: T): T {
  const hit = envs.get(env);
  if (hit) return hit as T;
  const wrapped = new Proxy(env, {
    get(target, prop) {
      const value = Reflect.get(target, prop, target) as unknown;
      return prop === 'AGENT_HUB' ? wrapNamespace(target as AnyEnv, value as Namespace | undefined) : value;
    },
  });
  envs.set(env, wrapped as AnyEnv);
  return wrapped;
}

const workerWithNode: typeof worker = {
  ...worker,
  fetch: (request, env, ctx) => worker.fetch(request, envWithNode(env), ctx),
};
export default workerWithNode;
