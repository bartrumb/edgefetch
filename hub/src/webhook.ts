/** Signed webhooks for crawls and agent runs. */
import { bytesToHex } from './bytes';
import { getActiveRequestTracer, type RequestTracer, type TraceContext } from './otel';
import { sanitizeUrlForSpan } from './span-redaction';
import { validatePublicHttpsTargetUrl } from './public-url';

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

export async function signWebhookPayload(secret: string, timestampSec: number, rawJson: string): Promise<string> {
  const enc = new TextEncoder();
  const key = await crypto.subtle.importKey('raw', enc.encode(secret), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const sigBuf = await crypto.subtle.sign('HMAC', key, enc.encode(`${timestampSec}.${rawJson}`));
  return bytesToHex(sigBuf);
}

/** Delivers an SSRF-validated, HMAC-SHA256 signed webhook event (`X-EdgeFetch-Signature: sha256=<hex>`). */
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
  if (Array.isArray(webhook.events) && webhook.events.length > 0 && !webhook.events.includes(event)) {
    return { delivered: false };
  }
  const urlCheck = validatePublicHttpsTargetUrl(webhook.url, selfHost);
  if (!urlCheck.ok) {
    return { delivered: false };
  }

  const signingSecret = (webhook.secret ?? defaultSecret ?? '').trim();
  const activeTracer = getActiveRequestTracer(params.tracer);

  const runDelivery = async (): Promise<{ delivered: boolean; status?: number }> => {
    const tsSec = Math.floor(Date.now() / 1000);
    const bodyJson = JSON.stringify({
      event,
      crawlId,
      timestamp: tsSec,
      ...(webhook.metadata ? { metadata: webhook.metadata } : {}),
      data,
    });

    const headers = new Headers({
      'content-type': 'application/json',
      'user-agent': 'EdgeFetch-Webhook/2.0',
      'x-edgefetch-event': event,
      'x-edgefetch-timestamp': String(tsSec),
    });
    if (signingSecret) {
      const sigHex = await signWebhookPayload(signingSecret, tsSec, bodyJson);
      headers.set('x-edgefetch-signature', `sha256=${sigHex}`);
    }

    try {
      const res = await fetchFn(urlCheck.url.toString(), {
        method: 'POST',
        headers,
        body: bodyJson,
        redirect: 'manual',
        signal: AbortSignal.timeout(10_000),
      });
      await res.body?.cancel().catch(() => undefined);
      return { delivered: res.status >= 200 && res.status < 300, status: res.status };
    } catch {
      return { delivered: false };
    }
  };

  if (!activeTracer) {
    return runDelivery();
  }
  return activeTracer.withSpan(
    'edgefetch.webhook',
    {
      kind: 3,
      attributes: {
        'webhook.event': event,
        'crawl.id': crawlId,
        'url.full': sanitizeUrlForSpan(urlCheck.url.toString()),
        'webhook.signed': Boolean(signingSecret),
      },
    },
    async (whSpan) => {
      const out = await runDelivery();
      if (out.status !== undefined) {
        whSpan.setAttribute('http.response.status_code', out.status);
      }
      whSpan.setAttribute('webhook.delivered', out.delivered);
      whSpan.setStatus(out.delivered);
      return out;
    },
  );
}
