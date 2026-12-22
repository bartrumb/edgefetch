import type { RelayReplyBody, RelayRequestBody } from '../../src/node-relay';

/**
 * Browser-session wire-protocol harness for offline tests that exercise Hub session pinning,
 * `closeSession` propagation, `blockTrackers` forwarding, and OTLP scrubbing without headless Chrome.
 * Rejects any relay request that is not a browser-required `/v1/interact` or `renderMode: "always"` call.
 */
export type BrowserSessionProtocolHarness = (
  payload: Record<string, unknown>,
  relay: RelayRequestBody,
) => Promise<{ status?: number; body: Record<string, unknown> }>;

/** Backward-compatible alias until remaining suites migrate to `BrowserSessionProtocolHarness`. */
export type TestBrowser = BrowserSessionProtocolHarness;

export async function askBrowserSessionProtocolHarness(
  harness: BrowserSessionProtocolHarness,
  relay: RelayRequestBody,
): Promise<RelayReplyBody> {
  const payload = JSON.parse(Buffer.from(relay.bodyB64 ?? '', 'base64').toString('utf8')) as Record<string, unknown>;
  const isBrowserCall =
    relay.path === '/v1/interact' ||
    (relay.path === '/v1/scrape' && payload.renderMode === 'always');
  if (!isBrowserCall) {
    throw new Error(`BrowserSessionProtocolHarness only handles browser relay requests, got ${relay.path}`);
  }
  const { status = 200, body } = await harness(payload, relay);
  return { status, headers: { 'content-type': 'application/json' }, bodyB64: Buffer.from(JSON.stringify(body)).toString('base64') } as RelayReplyBody;
}

export const askBrowser = askBrowserSessionProtocolHarness;
