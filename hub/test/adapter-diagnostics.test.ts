import assert from 'node:assert/strict';
import test from 'node:test';
import { configureAdapterDiagnostics } from '../src/adapter-diagnostics.ts';
import { RequestTracer } from '../src/otel.ts';
import { executeScrapeCall } from '../src/scrape.ts';

const url = 'https://pubmed.ncbi.nlm.nih.gov/123/';
const html = `<html><head><title>T</title></head><body><main><h1>T</h1><p>${'A redesigned page with plain words. '.repeat(20)}</p></main></body></html>`;

async function scrapeLogged(env: { EDGEFETCH_ADAPTER_DIAGNOSTICS?: string }) {
  const lines: string[] = [];
  const realLog = console.log;
  const tracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  configureAdapterDiagnostics(env);
  console.log = (...args: unknown[]) => void lines.push(args.map(String).join(' '));
  try {
    const res = await tracer.withSpan('edgefetch.scrape', () =>
      executeScrapeCall({
        payload: { url, discoverLlmsTxt: false },
        env: {},
        executeHubFetch: async (_target, body) => {
          const req = (JSON.parse(body) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
          const isPage = req.url === url;
          return {
            status: 200,
            via: 'agent:test',
            bodyText: JSON.stringify({
              results: [
                {
                  id: req.id,
                  url: req.url,
                  finalUrl: req.url,
                  status: isPage ? 200 : 404,
                  outcome: isPage ? 'ok' : 'error',
                  contentType: 'text/html',
                  body: isPage ? html : '',
                },
              ],
            }),
          };
        },
      }),
    );
    return { markdown: res.body.markdown, lines: lines.filter((l) => l.includes('adapter_diagnostic')), spans: JSON.stringify(tracer.getRecordedSpans()) };
  } finally {
    console.log = realLog;
    configureAdapterDiagnostics({});
  }
}

test('adapter diagnostics: off by default, on with the startup variable, and never change the result', async () => {
  const off = await scrapeLogged({});
  assert.deepEqual(off.lines, []);
  assert.equal(off.spans.includes('edgefetch.adapter_diagnostics'), false);

  const on = await scrapeLogged({ EDGEFETCH_ADAPTER_DIAGNOSTICS: '1' });
  const entry = on.lines.map((l) => JSON.parse(l) as Record<string, string>).find((e) => e.outcome === 'generic_fallback');
  assert.ok(entry, on.lines.join('\n'));
  assert.equal(entry.host, 'pubmed.ncbi.nlm.nih.gov');
  assert.ok(entry.adapter && entry.traceId);
  assert.equal(on.lines.some((l) => l.includes('/123')), false);
  assert.ok(on.spans.includes('edgefetch.adapter_diagnostics'));
  assert.equal(on.markdown, off.markdown);

  assert.deepEqual((await scrapeLogged({ EDGEFETCH_ADAPTER_DIAGNOSTICS: '0' })).lines, []);
});
