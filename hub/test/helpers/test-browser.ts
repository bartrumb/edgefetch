import type { RelayReplyBody, RelayRequestBody } from '../../src/node-relay';

/**
 * What a node's browser answers. The Go test node has no browser, so a test about browser sessions says what one would
 * return. The Worker's test environment holds it as `TEST_BROWSER`.
 */
export type TestBrowser = (
  payload: Record<string, unknown>,
  relay: RelayRequestBody,
) => Promise<{ status?: number; body: Record<string, unknown> }>;

export async function askBrowser(browser: TestBrowser, relay: RelayRequestBody): Promise<RelayReplyBody> {
  const payload = JSON.parse(Buffer.from(relay.bodyB64 ?? '', 'base64').toString('utf8')) as Record<string, unknown>;
  const { status = 200, body } = await browser(payload, relay);
  return { status, headers: { 'content-type': 'application/json' }, bodyB64: Buffer.from(JSON.stringify(body)).toString('base64') } as RelayReplyBody;
}
