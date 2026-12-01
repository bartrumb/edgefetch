#!/usr/bin/env node
/**
 * Web-search provider manifest compiler (`hub/scripts/compile-search-providers.mjs`).
 *
 * Parses `internal/websearch/providers/*.yaml` with the same vetted `yaml` 1.2 Core settings as the site-adapter
 * compiler (no aliases, no merge keys, unique keys), checks every key against a strict schema, and writes deterministic
 * `internal/websearch/providers/compiled.json`, which the Go package `internal/websearch` embeds (and so the WASM
 * engine the Worker calls). A provider is configuration: endpoint, request template, reply mapping, cost and
 * capabilities. Request building and reply parsing live once, in Go.
 *
 * `--check` fails when compiled.json is stale instead of rewriting it.
 */

import { readdirSync, readFileSync, writeFileSync, existsSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseDocument } from 'yaml';

const hubRoot = process.env.EDGEFETCH_HUB_ROOT
  ? resolve(process.env.EDGEFETCH_HUB_ROOT)
  : resolve(dirname(fileURLToPath(import.meta.url)), '..');
const dir = join(resolve(hubRoot, '..'), 'internal', 'websearch', 'providers');
const outPath = join(dir, 'compiled.json');
const checkOnly = process.argv.includes('--check');

if (!existsSync(dir)) {
  // Hub-only checkouts (Deploy to Cloudflare) have no internal/; the prebuilt WASM engine already embeds the providers.
  console.log('ℹ No internal/websearch/providers in this checkout; skipping search provider compile.');
  process.exit(0);
}

const ID_RE = /^[a-z][a-z0-9-]{1,31}$/;
const SECRET_RE = /^[A-Z][A-Z0-9_]{2,63}_(?:API_KEY|API_TOKEN)$/;
const HEADER_RE = /^[a-z][a-z0-9-]{1,63}$/;
const PARAM_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;
const PATH_RE = /^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$/;
const PLACEHOLDER_RE = /\{([A-Za-z.]+)\}/g;
const PLACEHOLDERS = new Set([
  'query',
  'count',
  'timeRange',
  'includeDomains',
  'excludeDomains',
  'country',
  'COUNTRY',
  'language',
  'category',
]);
const TIME_RANGES = ['day', 'week', 'month', 'year'];

const errors = [];
function fail(file, msg) {
  errors.push(`${file}: ${msg}`);
}

function isPlainObject(v) {
  return v !== null && typeof v === 'object' && !Array.isArray(v);
}

function allowKeys(file, where, obj, keys) {
  if (!isPlainObject(obj)) {
    fail(file, `${where} must be a map`);
    return false;
  }
  for (const k of Object.keys(obj)) {
    if (!keys.includes(k)) fail(file, `${where}: unknown key "${k}" (allowed: ${keys.join(', ')})`);
  }
  return true;
}

function checkPlaceholders(file, where, value, vars) {
  if (typeof value === 'string') {
    for (const m of value.matchAll(PLACEHOLDER_RE)) {
      const name = m[1];
      if (name.startsWith('var.')) {
        if (!vars.has(name.slice(4))) fail(file, `${where}: {${name}} names an undeclared var`);
      } else if (!PLACEHOLDERS.has(name)) {
        fail(file, `${where}: unknown placeholder {${name}}`);
      }
    }
  } else if (isPlainObject(value)) {
    for (const [k, v] of Object.entries(value)) {
      if (!PARAM_NAME_RE.test(k)) fail(file, `${where}: bad nested key "${k}"`);
      checkPlaceholders(file, `${where}.${k}`, v, vars);
    }
  } else if (Array.isArray(value)) {
    fail(file, `${where}: list values are not supported (use {includeDomains} / {excludeDomains})`);
  } else if (!['number', 'boolean'].includes(typeof value)) {
    fail(file, `${where}: unsupported value type`);
  }
}

function validate(file, m) {
  if (!allowKeys(file, 'manifest', m, ['id', 'name', 'secret', 'auth', 'request', 'response', 'cost', 'capabilities'])) return;
  if (typeof m.id !== 'string' || !ID_RE.test(m.id)) fail(file, 'id must match ' + ID_RE);
  if (`${m.id}.yaml` !== file) fail(file, `file name must be ${m.id}.yaml`);
  if (typeof m.name !== 'string' || !m.name.trim()) fail(file, 'name is required');
  if (m.secret !== undefined && (typeof m.secret !== 'string' || !SECRET_RE.test(m.secret))) {
    fail(file, 'secret must be an env var name ending in _API_KEY or _API_TOKEN');
  }
  if (m.secret !== undefined) {
    if (allowKeys(file, 'auth', m.auth, ['header', 'prefix'])) {
      if (typeof m.auth.header !== 'string' || !HEADER_RE.test(m.auth.header)) fail(file, 'auth.header must be a lowercase header name');
      if (m.auth.prefix !== undefined && (typeof m.auth.prefix !== 'string' || /[\r\n]/.test(m.auth.prefix))) {
        fail(file, 'auth.prefix must be a single-line string');
      }
    }
  } else if (m.auth !== undefined) {
    fail(file, 'auth needs secret');
  }

  const r = m.request;
  if (
    !allowKeys(file, 'request', r, [
      'method',
      'url',
      'timeoutMs',
      'minGapMs',
      'query',
      'params',
      'retryWithoutOptionalOn',
      'count',
      'timeRange',
      'vars',
      'binding',
    ])
  ) {
    return;
  }
  if (!['GET', 'POST'].includes(r.method)) fail(file, 'request.method must be GET or POST');
  const vars = new Set(Object.keys(r.vars ?? {}));
  if (typeof r.url !== 'string' || !/^(?:https:\/\/|\{var\.[A-Za-z]+\})/.test(r.url)) {
    fail(file, 'request.url must be an https URL or start with a {var.*} base');
  } else {
    checkPlaceholders(file, 'request.url', r.url, vars);
    for (const m2 of r.url.matchAll(PLACEHOLDER_RE)) {
      if (!m2[1].startsWith('var.')) fail(file, 'request.url may only use {var.*} placeholders');
    }
  }
  for (const k of ['timeoutMs', 'minGapMs']) {
    if (!Number.isInteger(r[k]) || r[k] < 0 || r[k] > 60_000) fail(file, `request.${k} must be an integer 0..60000`);
  }
  if (r.query !== undefined && allowKeys(file, 'request.query', r.query, ['siteFromSingleIncludeDomain', 'maxWords', 'maxChars'])) {
    if (r.query.siteFromSingleIncludeDomain !== undefined && typeof r.query.siteFromSingleIncludeDomain !== 'boolean') {
      fail(file, 'request.query.siteFromSingleIncludeDomain must be boolean');
    }
    for (const k of ['maxWords', 'maxChars']) {
      if (r.query[k] !== undefined && (!Number.isInteger(r.query[k]) || r.query[k] < 1)) fail(file, `request.query.${k} must be a positive integer`);
    }
  }
  if (!Array.isArray(r.params) || r.params.length === 0) {
    fail(file, 'request.params must be a non-empty list');
  } else {
    const seen = new Set();
    for (const [i, p] of r.params.entries()) {
      const where = `request.params[${i}]`;
      if (!allowKeys(file, where, p, ['name', 'value', 'optional', 'rest', 'binding', 'jsonOnly'])) continue;
      if (typeof p.name !== 'string' || !PARAM_NAME_RE.test(p.name)) fail(file, `${where}.name is invalid`);
      const scope = p.rest ? 'rest' : p.binding ? 'binding' : 'both';
      if (seen.has(`${p.name}:${scope}`) || (scope === 'both' && (seen.has(`${p.name}:rest`) || seen.has(`${p.name}:binding`)))) {
        fail(file, `${where}: duplicate param "${p.name}"`);
      }
      seen.add(`${p.name}:${scope}`);
      if (p.value === undefined) fail(file, `${where}.value is required`);
      else checkPlaceholders(file, `${where}.value`, p.value, vars);
      for (const k of ['optional', 'rest', 'binding', 'jsonOnly']) {
        if (p[k] !== undefined && typeof p[k] !== 'boolean') fail(file, `${where}.${k} must be boolean`);
      }
      if ((p.rest || p.binding) && r.binding === undefined) fail(file, `${where}: rest/binding needs request.binding`);
      if (r.method === 'GET' && isPlainObject(p.value)) fail(file, `${where}: GET params must be scalar`);
    }
  }
  if (r.retryWithoutOptionalOn !== undefined) {
    if (!Array.isArray(r.retryWithoutOptionalOn) || !r.retryWithoutOptionalOn.every((s) => Number.isInteger(s) && s >= 400 && s <= 499)) {
      fail(file, 'request.retryWithoutOptionalOn must be a list of 4xx statuses');
    }
  }
  if (r.count !== undefined && allowKeys(file, 'request.count', r.count, ['min', 'max'])) {
    if (!Number.isInteger(r.count.min) || !Number.isInteger(r.count.max) || r.count.min < 1 || r.count.max < r.count.min || r.count.max > 100) {
      fail(file, 'request.count needs integer min <= max within 1..100');
    }
  }
  if (r.timeRange !== undefined && allowKeys(file, 'request.timeRange', r.timeRange, TIME_RANGES)) {
    for (const [k, v] of Object.entries(r.timeRange)) {
      if (typeof v !== 'string' || !v) fail(file, `request.timeRange.${k} must be a string`);
    }
  }
  if (r.binding !== undefined && (typeof r.binding !== 'string' || !/^AI\.[a-z]+$/.test(r.binding))) {
    fail(file, 'request.binding must name a Workers AI method, e.g. AI.websearch');
  }
  if (r.vars !== undefined && isPlainObject(r.vars)) {
    for (const [name, v] of Object.entries(r.vars)) {
      if (!/^[a-z][A-Za-z]{1,31}$/.test(name)) fail(file, `request.vars.${name}: bad var name`);
      if (!allowKeys(file, `request.vars.${name}`, v ?? {}, ['required', 'requiredForRest', 'httpBase', 'list', 'pattern', 'enum', 'default'])) continue;
      if (v.list !== undefined && (v.list !== true || !v.httpBase)) fail(file, `request.vars.${name}.list needs httpBase`);
      if (v.pattern !== undefined) {
        try {
          new RegExp(v.pattern);
        } catch {
          fail(file, `request.vars.${name}.pattern is not a valid regex`);
        }
        if (!/^\^.*\$$/.test(v.pattern)) fail(file, `request.vars.${name}.pattern must be anchored`);
      }
      if (v.enum !== undefined && (!Array.isArray(v.enum) || !v.enum.every((e) => typeof e === 'string' && e))) {
        fail(file, `request.vars.${name}.enum must be a list of strings`);
      }
      if (v.default !== undefined && typeof v.default !== 'string') fail(file, `request.vars.${name}.default must be a string`);
    }
  }

  const resp = m.response;
  if (allowKeys(file, 'response', resp, ['lists', 'maxItemsPerCount', 'retryAfterBodyField', 'htmlFallback'])) {
    if (resp.htmlFallback !== undefined && !['searxng'].includes(resp.htmlFallback)) fail(file, 'response.htmlFallback must be a known HTML parser (searxng)');
    if (resp.htmlFallback !== undefined && r.method !== 'GET') fail(file, 'response.htmlFallback needs a GET request');
    if (resp.maxItemsPerCount !== undefined && (!Number.isInteger(resp.maxItemsPerCount) || resp.maxItemsPerCount < 1)) {
      fail(file, 'response.maxItemsPerCount must be a positive integer');
    }
    if (resp.retryAfterBodyField !== undefined && (typeof resp.retryAfterBodyField !== 'string' || !PATH_RE.test(resp.retryAfterBodyField))) {
      fail(file, 'response.retryAfterBodyField must be a field path');
    }
    if (!Array.isArray(resp.lists) || resp.lists.length === 0) {
      fail(file, 'response.lists must be a non-empty list');
    } else {
      for (const [i, l] of resp.lists.entries()) {
        const where = `response.lists[${i}]`;
        if (
          !allowKeys(file, where, l, ['path', 'single', 'url', 'title', 'snippet', 'extraSnippets', 'compose', 'dates', 'snippetMaxChars', 'fetchUrl'])
        ) {
          continue;
        }
        const paths = Array.isArray(l.path) ? l.path : [l.path];
        if (paths.length === 0 || !paths.every((p) => typeof p === 'string' && PATH_RE.test(p))) fail(file, `${where}.path must be a field path or list of them`);
        for (const k of ['url', 'title', 'snippet', 'extraSnippets']) {
          if (l[k] !== undefined && (typeof l[k] !== 'string' || !PATH_RE.test(l[k]))) fail(file, `${where}.${k} must be a field path`);
        }
        if (typeof l.url !== 'string') fail(file, `${where}.url is required`);
        if (l.dates !== undefined && (!Array.isArray(l.dates) || !l.dates.every((d) => typeof d === 'string' && PATH_RE.test(d)))) {
          fail(file, `${where}.dates must be a list of field paths`);
        }
        for (const k of ['single', 'compose', 'fetchUrl']) {
          if (l[k] !== undefined && typeof l[k] !== 'boolean') fail(file, `${where}.${k} must be boolean`);
        }
        if (l.snippetMaxChars !== undefined && (!Number.isInteger(l.snippetMaxChars) || l.snippetMaxChars < 50)) {
          fail(file, `${where}.snippetMaxChars must be an integer >= 50`);
        }
      }
    }
  }

  if (allowKeys(file, 'cost', m.cost, ['usdPerRequest', 'basis'])) {
    if (typeof m.cost.usdPerRequest !== 'number' || m.cost.usdPerRequest < 0 || m.cost.usdPerRequest > 1) {
      fail(file, 'cost.usdPerRequest must be a number in 0..1');
    }
    if (typeof m.cost.basis !== 'string' || !m.cost.basis.trim()) fail(file, 'cost.basis is required');
  }
  if (allowKeys(file, 'capabilities', m.capabilities, ['domainFilter', 'timeRange', 'freshness'])) {
    if (!['native', 'site', 'none'].includes(m.capabilities.domainFilter)) fail(file, 'capabilities.domainFilter must be native, site or none');
    if (typeof m.capabilities.timeRange !== 'boolean') fail(file, 'capabilities.timeRange must be boolean');
    if (!['high', 'normal', 'low'].includes(m.capabilities.freshness)) fail(file, 'capabilities.freshness must be high, normal or low');
    if (m.capabilities.timeRange !== (r.timeRange !== undefined)) fail(file, 'capabilities.timeRange must match whether request.timeRange is set');
  }
}

const files = readdirSync(dir)
  .filter((f) => f.endsWith('.yaml'))
  .sort();
const providers = [];
for (const file of files) {
  const text = readFileSync(join(dir, file), 'utf8');
  if (/[^\x09\x0a\x0d\x20-\x7e]/.test(text.replace(/^#.*$/gm, ''))) fail(file, 'non-ASCII outside comments');
  const doc = parseDocument(text, { version: '1.2', schema: 'core', merge: false, uniqueKeys: true, maxAliasCount: 0 });
  if (doc.errors.length > 0) {
    fail(file, doc.errors.map((e) => e.message).join('; '));
    continue;
  }
  const m = doc.toJS({ maxAliasCount: 0 });
  validate(file, m);
  providers.push(m);
}

if (errors.length > 0) {
  for (const e of errors) console.error(`✖ ${e}`);
  process.exit(1);
}

const out = `${JSON.stringify({ version: 1, providers }, null, 2)}\n`;
const existing = existsSync(outPath) ? readFileSync(outPath, 'utf8').replace(/\r\n/g, '\n') : '';
if (checkOnly) {
  if (existing !== out) {
    console.error('✖ internal/websearch/providers/compiled.json is stale; run `npm run adapter:compile`.');
    process.exit(1);
  }
  console.log(`✔ ${providers.length} search provider manifests are current.`);
} else {
  if (existing !== out) writeFileSync(outPath, out, 'utf8');
  console.log(`✔ Compiled ${providers.length} search provider manifests -> internal/websearch/providers/compiled.json`);
}
