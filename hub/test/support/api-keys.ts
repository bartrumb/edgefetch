// Test support: not part of the Worker.
import { callGoOfficialExtra } from '../../src/api-keys.ts';

export function resolveOfficialApiExtraHeaders(params: {
  provider: string;
  targetUrl?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
  baseHeaders?: Record<string, string>;
}): Record<string, string> | undefined {
  const res = callGoOfficialExtra({
    kind: 'extra',
    provider: params.provider,
    targetUrl: params.targetUrl,
    callerApiKeys: params.callerApiKeys,
    callerHeaders: params.callerHeaders,
    env: params.env,
    baseHeaders: params.baseHeaders,
    includeNonce: true,
  });
  return res.extraHeaders && Object.keys(res.extraHeaders).length > 0 ? res.extraHeaders : undefined;
}
