/**
 * Connects a test node to the production Worker.
 *
 * The hub only gets pages from nodes, so a suite that checks what the hub does with a page needs one. This leaves the
 * Worker and the coordinator as they are. When no node is connected, `ask` answers in place of one: it runs the job on
 * the real Go node (cmd/edgefetch/hub_test_node_test.go), for which the test plays the internet. Suites about routing
 * or a missing node import `src/index` directly.
 */
import worker from '../../src/index';
import type { AgentDispatchResult } from '../../src/agent-hub';
import type { RelayOptions, RelayReplyBody, RelayRequestBody } from '../../src/node-relay';
import { askBrowserSessionProtocolHarness, type BrowserSessionProtocolHarness } from './test-browser';

export const TEST_NODE_SITE = 'test-node';

type AnyEnv = Record<string, unknown>;
type Namespace = { idFromName(name: string): unknown; get(id: unknown): Record<string, unknown> };

export interface TestNodeJob {
  relay?: RelayRequestBody;
  call?: unknown;
  robotsBypassHosts?: string[];
  trace?: Record<string, string>;
}

/** Runs a job on the Go node and returns its answer as JSON text. */
export type AskTestNode = (env: AnyEnv, job: TestNodeJob) => Promise<string>;

function nodeMethods(env: AnyEnv, ask: AskTestNode) {
  return {
    async dispatchFetch(body: string, trace: Record<string, string>, _site?: string, _policy?: unknown, bypass?: string[]): Promise<AgentDispatchResult> {
      const call = JSON.parse(body) as { requests?: unknown[] };
      const text = await ask(env, { call, trace, ...(bypass ? { robotsBypassHosts: bypass } : {}) });
      return { ok: true, siteId: TEST_NODE_SITE, bodyText: text };
    },
    async relayToNode(relay: RelayRequestBody, opts: RelayOptions = {}): Promise<{ siteId: string; reply: RelayReplyBody } | null> {
      if (opts.site && opts.site !== TEST_NODE_SITE) return null;
      if (opts.needsBrowser) {
        const browser = (env.BROWSER_SESSION_PROTOCOL_HARNESS ?? env.TEST_BROWSER) as BrowserSessionProtocolHarness | undefined;
        return browser ? { siteId: TEST_NODE_SITE, reply: await askBrowserSessionProtocolHarness(browser, relay) } : null;
      }
      return { siteId: TEST_NODE_SITE, reply: JSON.parse(await ask(env, { relay })) as RelayReplyBody };
    },
  };
}

const namespaces = new WeakMap<object, Namespace>();

function wrapNamespace(env: AnyEnv, real: Namespace | undefined, ask: AskTestNode): Namespace {
  const key = (real ?? env) as object;
  const hit = namespaces.get(key);
  if (hit) return hit;
  const node = nodeMethods(env, ask);
  const wrapped: Namespace = {
    idFromName: (name) => (real ? real.idFromName(name) : name),
    get: (id) =>
      new Proxy(real ? real.get(id) : {}, {
        get(target, prop) {
          const value = Reflect.get(target, prop, target) as unknown;
          // Call through the stub: a workerd RPC method is itself a proxy, so `.bind` / `.call` would be sent as RPC calls.
          const method = (...args: unknown[]) => (target[prop as string] as (...a: unknown[]) => unknown)(...args);
          if (prop === 'dispatchFetch') {
            return async (...args: Parameters<typeof node.dispatchFetch>) => {
              const out = typeof value === 'function' ? ((await method(...args)) as AgentDispatchResult) : null;
              return out && (out.ok || out.error !== 'no_agents') ? out : node.dispatchFetch(...args);
            };
          }
          if (prop === 'relayToNode') {
            return async (...args: Parameters<typeof node.relayToNode>) =>
              (typeof value === 'function' ? await method(...args) : null) ?? node.relayToNode(...args);
          }
          return typeof value === 'function' ? method : value;
        },
      }),
  };
  namespaces.set(key, wrapped);
  return wrapped;
}

const envs = new WeakMap<object, AnyEnv>();

export function connectNode(ask: AskTestNode): { worker: typeof worker; envWithNode: <T extends object>(env: T) => T } {
  const envWithNode = <T extends object>(env: T): T => {
    const hit = envs.get(env);
    if (hit) return hit as T;
    const wrapped = new Proxy(env, {
      get(target, prop) {
        const value = Reflect.get(target, prop, target) as unknown;
        return prop === 'AGENT_HUB' ? wrapNamespace(target as AnyEnv, value as Namespace | undefined, ask) : value;
      },
    });
    envs.set(env, wrapped as AnyEnv);
    return wrapped;
  };
  return { envWithNode, worker: { ...worker, fetch: (request, env, ctx) => worker.fetch(request, envWithNode(env), ctx) } };
}
