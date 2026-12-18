/** Why a page could not be read, and what the caller can do about it. Decided in Go (internal/jobs). */
import { callCoreWasm } from './wasm-bridge';

/** What a page charges, from its `402 Payment Required` answer. */
export interface PaymentTerms {
  x402Version?: number;
  scheme?: string;
  price?: string;
  amount?: string;
  maxAmountRequired?: string;
  asset?: string;
  currency?: string;
  network?: string;
  payTo?: string;
  resource?: string;
  description?: string;
  invoice?: string;
  macaroon?: string;
  extra?: { name?: string; version?: string; decimals?: number };
  [k: string]: unknown;
}

export interface BlockedSuggestion {
  reason: 'robots' | 'challenge' | 'content-signal' | 'payment_required';
  host?: string;
  signal?: string;
  price?: string;
  terms?: PaymentTerms;
  suggestion: string;
}

export interface RedirectAnalysis {
  redirected: boolean;
  redirectNote?: string;
  filtersMayBeLost?: boolean;
}

const PAYMENT_HEADERS = new Set(['payment-required', 'x-payment-required', 'www-authenticate']);

/** Compares the requested address with the one that answered. */
export function analyzeUrlRedirect(requestedUrl: string, finalUrl?: string): RedirectAnalysis {
  if (!finalUrl || !requestedUrl) return { redirected: false };
  return callCoreWasm<{ analysis: RedirectAnalysis }>('jobs_analyze_redirect', { requestedUrl, finalUrl }).analysis;
}

export function buildBlockedInfo(
  url: string,
  outcome?: unknown,
  problem?: unknown,
  status?: unknown,
  payment?: { headers?: Record<string, string | undefined>; rawBody?: string },
): BlockedSuggestion | null {
  const headers = Object.entries(payment?.headers ?? {}).flatMap(([name, value]) =>
    PAYMENT_HEADERS.has(name.toLowerCase()) && value?.trim() ? [[name.toLowerCase(), value.trim()]] : [],
  );
  const rawBody = payment?.rawBody ?? '';
  return callCoreWasm<{ blocked: BlockedSuggestion | null }>('jobs_build_blocked', {
    url: String(url ?? ''),
    outcome: typeof outcome === 'string' ? outcome : '',
    problem: typeof problem === 'string' ? problem : '',
    status: typeof status === 'number' && Number.isFinite(status) ? status : 0,
    headers: Object.fromEntries(headers),
    rawBody: rawBody.length <= 65_536 ? rawBody : '',
  }).blocked;
}
