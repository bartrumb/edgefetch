import type { AskNode } from '../../src/node-processing';
import { nodeReading, type SiteReplies } from './ask-node';
import {
  capturedFixtureResponse as rawCapturedFixtureResponse,
  loadCapturedFixture as rawLoadCapturedFixture,
} from './captured-fixtures.mjs';

export interface CapturedFixture {
  readonly url: string;
  readonly capturedAt: string;
  readonly status: number;
  readonly headers: Readonly<Record<string, string>>;
  readonly body: string;
}

export function loadCapturedFixture(name: string): CapturedFixture {
  return rawLoadCapturedFixture(name) as CapturedFixture;
}

export function capturedFixtureResponse(
  nameOrFixture: string | CapturedFixture,
  opts?: { status?: number; headers?: Record<string, string> },
): Response {
  return rawCapturedFixtureResponse(nameOrFixture, opts) as Response;
}

export interface CapturedSiteReplyOverrides {
  status?: number;
  contentType?: string;
  headers?: Record<string, string>;
  finalUrl?: string;
}

/** Answers `nodeReading(...)` batch requests from a dated captured fixture. */
export function capturedSiteReplies(
  nameOrFixture: string | CapturedFixture,
  overrides: CapturedSiteReplyOverrides = {},
): SiteReplies {
  const fixture = typeof nameOrFixture === 'string' ? loadCapturedFixture(nameOrFixture) : nameOrFixture;
  const contentType = overrides.contentType ?? fixture.headers['content-type'] ?? 'text/html; charset=utf-8';
  const headers = { ...fixture.headers, ...(overrides.headers ?? {}) };
  const status = overrides.status ?? fixture.status;
  return async (_target, rawBody) => {
    const reqs = (JSON.parse(String(rawBody)) as { requests?: Array<{ id?: string; url: string }> }).requests ?? [];
    return {
      status: 200,
      bodyText: JSON.stringify({
        results: reqs.map((req) => ({
          id: req.id ?? 'scrape',
          url: req.url,
          finalUrl: overrides.finalUrl ?? req.url,
          status,
          outcome: 'ok',
          contentType,
          headers,
          body: fixture.body,
        })),
      }),
    };
  };
}

/** Connects the real Go test node serving a dated captured fixture. */
export function nodeReadingCaptured(
  nameOrFixture: string | CapturedFixture,
  opts?: Parameters<typeof nodeReading>[1],
  overrides?: CapturedSiteReplyOverrides,
): AskNode {
  return nodeReading(capturedSiteReplies(nameOrFixture, overrides), opts);
}
