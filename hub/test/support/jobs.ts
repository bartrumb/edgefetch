// Test support: not part of the Worker.
import {
  type PayBasis,
  type PayPeriod,
  type NormalizedPay,
  type StructuredJobRecord,
  type X402PaymentTerms,
  extractPaymentHeadersRecord,
} from '../../src/jobs.ts';
import { callCoreWasm, callCoreWasmRaw } from '../../src/wasm-bridge';

// ── Pure-CPU Domain Wrappers (Delegated to Go `internal/jobs` via WASI) ─────────────────────────

export function inferPayBasis(labelOrContext: string): PayBasis {
  return callCoreWasm<{ basis: PayBasis }>('jobs_infer_pay_basis', {
    context: String(labelOrContext ?? ''),
  }).basis;
}

export function normalizePeriod(rawPeriod: unknown): PayPeriod {
  return callCoreWasm<{ period: PayPeriod }>('jobs_normalize_period', {
    period: typeof rawPeriod === 'string' ? rawPeriod : '',
  }).period;
}

export function formatNormalizedPay(pay: NormalizedPay | null | undefined): string {
  if (!pay || (pay.min === null && pay.max === null)) return '';
  return callCoreWasm<{ out: string }>('jobs_format_pay', { pay }).out;
}

export function salvageAshbyBoardFromTruncatedJson(raw: string): {
  salvaged: true;
  organizationName?: string;
  jobs: Array<Record<string, unknown>>;
} | null {
  if (!raw) return null;
  return (
    callCoreWasmRaw<{
      salvaged: { salvaged: true; organizationName?: string; jobs: Array<Record<string, unknown>> } | null;
    }>('jobs_salvage_ashby', null, raw).salvaged ?? null
  );
}

export function parsePublicJobFeedRecords(
  feedId: 'weworkremotely' | 'himalayas' | 'workingnomads',
  rawBody: string,
): StructuredJobRecord[] {
  if (!rawBody) return [];
  return (
    callCoreWasmRaw<{ records: StructuredJobRecord[] }>('jobs_parse_public_feed', { feedId }, rawBody).records ?? []
  );
}

export function parseX402PaymentTerms(
  status: unknown,
  headers?: Headers | Record<string, string | undefined>,
  rawBody?: string,
  expectedHost?: string,
): { price?: string; terms: X402PaymentTerms } | null {
  if (status !== 402) return null;
  return (
    callCoreWasm<{ result: { price?: string; terms: X402PaymentTerms } | null }>('jobs_parse_x402', {
      status: 402,
      headers: extractPaymentHeadersRecord(headers),
      rawBody: typeof rawBody === 'string' && rawBody.length <= 65_536 ? rawBody : '',
      expectedHost: expectedHost ?? '',
    }).result ?? null
  );
}

export function matchesAllowedCompanyOrDomain(
  job: StructuredJobRecord,
  allowedTokens: Set<string>,
  allowedBoardPrefixes: string[],
): boolean {
  const cappedCompany = typeof job.company === 'string' ? (job.company.length > 512 ? job.company.slice(0, 512) : job.company) : '';
  const cappedUrl = typeof job.url === 'string' ? (job.url.length > 2048 ? job.url.slice(0, 2048) : job.url) : '';
  return callCoreWasm<{ matched: boolean }>('jobs_match_company', {
    job: {
      title: '',
      company: cappedCompany,
      url: cappedUrl,
      applyUrl: cappedUrl,
      workplaceType: job.workplaceType ?? 'unknown',
      locations: [],
      pay: null,
      postedAt: null,
      source: job.source ?? '',
    },
    allowedTokens: [...allowedTokens].slice(0, 128).map((t) => (t.length > 256 ? t.slice(0, 256) : t)),
    allowedBoardPrefixes: allowedBoardPrefixes.slice(0, 64),
  }).matched;
}

export function isJobLegalBoilerplateChunk(text: string, heading = ''): boolean {
  return callCoreWasm<{ boilerplate: boolean }>('jobs_is_legal_boilerplate', {
    text: String(text ?? ''),
    heading: String(heading ?? ''),
  }).boilerplate;
}
