/** Signed webhooks for crawls and agent runs. */
import { bytesToHex } from './bytes';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { callCoreWasm } from './wasm-bridge';

export type WebhookEventType =
  | 'crawl.started'
  | 'crawl.page'
  | 'crawl.completed'
  | 'crawl.failed'
  | 'agent.started'
  | 'agent.action'
  | 'agent.completed'
  | 'agent.failed'
  | 'agent.cancelled';

export interface WebhookConfig {
  url: string;
  secret?: string;
  events?: WebhookEventType[];
  metadata?: Record<string, unknown>;
}

/** The HMAC-SHA256 of a delivery under the webhook's secret, in hex. */
export async function signWebhookPayload(secret: string, signed: string): Promise<string> {
  const enc = new TextEncoder();
  const key = await crypto.subtle.importKey('raw', enc.encode(secret), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  return bytesToHex(await crypto.subtle.sign('HMAC', key, enc.encode(signed)));
}

interface Prepared {
  /** Null if the caller did not ask for this event or the address is not public. */
  delivery: { body: string; headers: Record<string, string>; signed: string } | null;
  url: string;
  signatureHeader: string;
}

/** Sends the event of a job to its webhook, once. Go decides what is sent (`internal/crawljob`). */
export async function deliverSignedWebhook(params: {
  webhook: WebhookConfig;
  defaultSecret?: string;
  event: WebhookEventType;
  crawlId: string;
  data: Record<string, unknown>;
  selfHost?: string;
  fetchFn?: typeof fetch;
  tracer?: RequestTracer | TraceContext;
}): Promise<{ delivered: boolean; status?: number }> {
  const { webhook, defaultSecret, event, crawlId, data, selfHost, fetchFn = fetch } = params;
  const { delivery, url, signatureHeader } = callCoreWasm<Prepared>('webhook_delivery', {
    webhook, selfHost, event, jobId: crawlId, data, now: Math.floor(Date.now() / 1000),
  });
  if (!delivery) return { delivered: false };
  const secret = (webhook.secret ?? defaultSecret ?? '').trim();

  const send = async (): Promise<{ delivered: boolean; status?: number }> => {
    const headers = new Headers(delivery.headers);
    if (secret) headers.set(signatureHeader, `sha256=${await signWebhookPayload(secret, delivery.signed)}`);
    try {
      const res = await fetchFn(url, {
        method: 'POST',
        headers,
        body: delivery.body,
        redirect: 'manual',
        signal: AbortSignal.timeout(10_000),
      });
      await res.body?.cancel().catch(() => undefined);
      return { delivered: res.status >= 200 && res.status < 300, status: res.status };
    } catch {
      return { delivered: false };
    }
  };

  const tracer = getActiveRequestTracer(params.tracer);
  if (!tracer) return send();
  const attributes = { 'webhook.event': event, 'crawl.id': crawlId, 'url.full': url, 'webhook.signed': Boolean(secret) };
  return tracer.withSpan('edgefetch.webhook', { kind: 3, attributes }, async (span) => {
    const out = await send();
    if (out.status !== undefined) span.setAttribute('http.response.status_code', out.status);
    span.setAttribute('webhook.delivered', out.delivered);
    span.setStatus(out.delivered);
    return out;
  });
}
