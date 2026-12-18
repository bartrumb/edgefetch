/** The production Worker with a test node, for suites that run it in workerd (see miniflare-node.mjs). */
import { connectNode } from './with-node';

export const { worker, envWithNode } = connectNode(async (_env, job) => {
  const res = await fetch('https://test-node.invalid/', { method: 'POST', body: JSON.stringify(job) });
  const text = await res.text();
  if (!res.ok) throw new Error(`test node: HTTP ${res.status} ${text}`);
  return text;
});
