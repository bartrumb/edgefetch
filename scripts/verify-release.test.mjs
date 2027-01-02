// Tests for scripts/verify-release.mjs. Run: node --test scripts/verify-release.test.mjs
//
// Everything runs offline: a fake fetch serves one complete, correctly signed release (signed with an Ed25519 key made
// here, passed in as the pinned key), and each test breaks one thing in it. A URL the fake does not know throws, so a
// check that asks for something unexpected fails instead of passing on an empty answer.
import assert from 'node:assert/strict';
import { createHash, generateKeyPairSync, sign } from 'node:crypto';
import { test } from 'node:test';

import {
  expectedArchives,
  formatAnnotations,
  formatReport,
  formatSummary,
  verifyRelease,
} from './verify-release.mjs';

const TAG = 'v1.2.3';
const VERSION = '1.2.3';
const COMMIT = 'c'.repeat(40);
const TAG_OBJECT = 'a'.repeat(40);
const PUBLISHED = Date.parse('2026-03-01T12:00:00Z');
const HOUR = 3_600_000;
const API = 'https://api.github.com/repos/bartrumb/edgefetch';
const DOWNLOADS = 'https://github.com/bartrumb/edgefetch/releases/download';
const REGISTRY = 'https://registry.modelcontextprotocol.io/v0/servers?search=io.github.bartrumb/edgefetch&version=latest';
const FORMULA = 'https://raw.githubusercontent.com/bartrumb/homebrew-tap/HEAD/Formula/edgefetch.rb';
const HUB = 'https://hub.example.test';

const { publicKey, privateKey } = generateKeyPairSync('ed25519');
const publicKeyPem = publicKey.export({ type: 'spki', format: 'pem' });
const sha256 = (data) => createHash('sha256').update(data).digest('hex');
const json = (body, status = 200, headers = {}) => new Response(JSON.stringify(body), { status, headers });
const imageDigest = (name) => `sha256:${sha256(name)}`;

function formula(version, sums) {
  const entry = (target) => {
    const file = `edgefetch_${version}_${target}.tar.gz`;
    return `      url "${DOWNLOADS}/v${version}/${file}"\n      sha256 "${sums.get(file) ?? '0'.repeat(64)}"\n`;
  };
  return `class Edgefetch < Formula\n  version "${version}"\n  on_macos do\n${entry('darwin_arm64')}${entry('darwin_amd64')}  end\n  on_linux do\n${entry('linux_arm64')}${entry('linux_amd64')}  end\nend\n`;
}

// world builds the routes for a fully correct release of TAG that is also the latest one. `edit(parts)` may change
// the pieces before they are signed and served; `routes` can be changed afterwards to break a single endpoint.
function world(edit = () => {}) {
  const files = [...expectedArchives(VERSION), 'compiled.json', 'edgefetch-core.wasm', 'edgefetch-hub.tar.gz'];
  const parts = {
    sums: new Map(files.map((f) => [f, sha256(`contents of ${f}`)])),
    manifest: { tag: TAG, commit: COMMIT },
    latestTag: TAG,
    release: { tag_name: TAG, draft: false, prerelease: false, published_at: new Date(PUBLISHED).toISOString() },
    floating: {},
    agents: [{ siteId: 'node-one', version: VERSION }, { siteId: 'node-two', version: VERSION }],
  };
  edit(parts);
  const checksums = Buffer.from([...parts.sums].map(([f, s]) => `${s}  ${f}\n`).join(''));
  const manifestBytes = Buffer.from(`${JSON.stringify({ checksumsSha256: sha256(checksums), ...parts.manifest })}\n`);
  const signed = {
    'checksums.txt': checksums,
    'checksums.txt.sig': parts.checksumsSig ?? sign(null, checksums, privateKey),
    'release-manifest.json': manifestBytes,
    'release-manifest.json.sig': sign(null, manifestBytes, privateKey),
  };
  const assets = [
    ...Object.keys(signed).map((name) => ({ name })),
    ...[...parts.sums].map(([name, sum]) => ({ name, digest: `sha256:${sum}` })),
  ].filter((a) => !(parts.withoutAssets ?? []).includes(a.name));
  const release = { ...parts.release, assets };

  const routes = new Map();
  routes.set(`${API}/releases/latest`, () => json(parts.latestTag === TAG ? release : { tag_name: parts.latestTag, assets: [] }));
  routes.set(`${API}/releases/tags/${TAG}`, () => json(release));
  for (const [name, body] of Object.entries(signed)) routes.set(`${DOWNLOADS}/${TAG}/${name}`, () => new Response(body));
  routes.set(`${API}/git/ref/tags/${TAG}`, () => json({ ref: `refs/tags/${TAG}`, object: { type: 'tag', sha: TAG_OBJECT } }));
  routes.set(`${API}/git/tags/${TAG_OBJECT}`, () => json({ tag: TAG, object: { type: 'commit', sha: COMMIT } }));
  routes.set(`${API}/contents/addon/config.yaml?ref=${TAG}`, () => new Response(`name: "EdgeFetch"\nversion: "${VERSION}"\n`));

  const image = (repo, ref, digest, multiArch = true) => {
    const platforms = multiArch ? ['amd64', 'arm64'] : ['amd64'];
    const body = { manifests: platforms.map((architecture) => ({ platform: { os: 'linux', architecture } })) };
    routes.set(`https://ghcr.io/v2/bartrumb/${repo}/manifests/${ref}`, () => json(body, 200, { 'docker-content-digest': digest }));
  };
  for (const repo of ['edgefetch-agent', 'edgefetch', 'edgefetch-addon-amd64', 'edgefetch-addon-aarch64']) {
    routes.set(`https://ghcr.io/token?service=ghcr.io&scope=repository:bartrumb/${repo}:pull`, () => json({ token: `pull-${repo}` }));
  }
  image('edgefetch-agent', VERSION, imageDigest('agent'));
  image('edgefetch-agent', `${VERSION}-lite`, imageDigest('lite'));
  image('edgefetch', VERSION, imageDigest('all-in-one'));
  image('edgefetch-agent', 'latest', parts.floating.agentLatest ?? imageDigest('agent'));
  image('edgefetch-agent', 'lite', imageDigest('lite'));
  image('edgefetch', 'latest', imageDigest('all-in-one'));
  image('edgefetch-addon-amd64', VERSION, imageDigest('addon-amd64'), false);
  image('edgefetch-addon-aarch64', VERSION, imageDigest('addon-aarch64'), false);

  routes.set(REGISTRY, () => json({ servers: [{ server: { name: 'io.github.bartrumb/edgefetch', version: VERSION } }] }));
  routes.set('https://edgefetch.dev/openapi.json', () => json({ info: { version: VERSION } }));
  routes.set('https://edgefetch.dev/.well-known/edgefetch-bot.json', () => json({ bot: 'EdgeFetch', version: VERSION }));
  routes.set(FORMULA, () => new Response(formula(VERSION, parts.sums)));
  routes.set(`${HUB}/agents`, () => json({ connected: parts.agents.length, agents: parts.agents }));

  const requests = [];
  const fetchImpl = async (url, init = {}) => {
    requests.push({ url, headers: init.headers ?? {} });
    assert.ok(init.signal instanceof AbortSignal, `request to ${url} has no deadline`);
    const route = routes.get(url);
    if (!route) throw new Error(`unexpected request: ${url}`);
    return route();
  };
  return { routes, requests, fetchImpl, sums: parts.sums };
}

const verify = (w, { tag, now = PUBLISHED + HOUR, env = {} } = {}) => verifyRelease({ tag, fetchImpl: w.fetchImpl, publicKeyPem, env, now });
const byName = (result) => Object.fromEntries(result.checks.map((c) => [c.name, c]));
const statuses = (result) => Object.fromEntries(result.checks.map((c) => [c.name, c.status]));
const notFound = () => json({ message: 'Not Found' }, 404);

test('a complete release verifies, and only the unconfigured worker-node check is skipped', async () => {
  const result = await verify(world());
  assert.equal(result.tag, TAG);
  assert.equal(result.verdict, 'verified');
  const { 'worker-nodes': nodes, ...rest } = statuses(result);
  assert.equal(nodes, 'skipped');
  assert.equal(Object.keys(rest).length, 16);
  assert.deepEqual([...new Set(Object.values(rest))], ['ok'], JSON.stringify(result.checks, null, 2));
  assert.match(formatReport(result), /\nRELEASE VERIFIED v1\.2\.3$/);
});

test('with a hub configured, the worker-node check reads GET /agents and never prints the hub or node names', async () => {
  const env = { EDGEFETCH_HUB_URL: `${HUB}/`, EDGEFETCH_HUB_TOKEN: 'hub-secret' };
  const w = world();
  const result = await verify(w, { env });
  assert.deepEqual(byName(result)['worker-nodes'], { name: 'worker-nodes', status: 'ok', detail: 'all 2 connected nodes report 1.2.3' });
  assert.equal(w.requests.find((r) => r.url === `${HUB}/agents`).headers.authorization, 'Bearer hub-secret');

  const behind = world((p) => { p.agents[1].version = '1.2.2'; });
  const early = byName(await verify(behind, { env, now: PUBLISHED + 23 * HOUR }))['worker-nodes'];
  assert.equal(early.status, 'pending');
  assert.match(early.detail, /^1 of 2 connected nodes are on 1\.2\.3; 1 on 1\.2\.2 /);
  const late = await verify(behind, { env, now: PUBLISHED + 25 * HOUR });
  assert.equal(byName(late)['worker-nodes'].status, 'fail');

  const empty = world((p) => { p.agents = []; });
  assert.equal(byName(await verify(empty, { env, now: PUBLISHED + 25 * HOUR }))['worker-nodes'].status, 'fail');

  const down = world();
  down.routes.set(`${HUB}/agents`, () => { throw new TypeError(`connect failed for ${HUB}`); });
  const report = formatReport(await verify(down, { env }));
  assert.match(report, /FAIL  worker-nodes +GET <hub>\/agents: /);
  for (const text of [report, formatReport(late)]) assert.doesNotMatch(text, /hub\.example\.test|node-one|node-two|hub-secret/);
});

test('a release without one of its assets is broken', async () => {
  const result = await verify(world((p) => { p.withoutAssets = ['edgefetch-hub.tar.gz']; }));
  const assets = byName(result).assets;
  assert.equal(assets.status, 'fail');
  assert.match(assets.detail, /missing assets: edgefetch-hub\.tar\.gz/);
  assert.match(assets.detail, /in checksums\.txt but not an asset: edgefetch-hub\.tar\.gz/);
  assert.equal(result.verdict, 'broken');
  assert.match(formatReport(result), /\nRELEASE BROKEN v1\.2\.3 \(1\): assets$/);
});

test('checksums.txt must list the hub deploy assets and every archive GoReleaser builds', async () => {
  const result = await verify(world((p) => { p.sums.delete('compiled.json'); p.sums.delete(`edgefetch_${VERSION}_linux_mipsle.tar.gz`); }));
  const assets = byName(result).assets;
  assert.equal(assets.status, 'fail');
  assert.match(assets.detail, /not in checksums\.txt: compiled\.json, edgefetch_1\.2\.3_linux_mipsle\.tar\.gz/);
});

test('an asset whose GitHub digest differs from checksums.txt is broken', async () => {
  const w = world();
  const release = await (await w.routes.get(`${API}/releases/latest`)()).json();
  release.assets.find((a) => a.name === 'edgefetch-core.wasm').digest = `sha256:${'f'.repeat(64)}`;
  w.routes.set(`${API}/releases/latest`, () => json(release));
  assert.match(byName(await verify(w)).assets.detail, /asset digest differs from checksums\.txt: edgefetch-core\.wasm/);
});

test('a signature made by another key is broken', async () => {
  const other = generateKeyPairSync('ed25519').privateKey;
  const result = await verify(world((p) => { p.checksumsSig = sign(null, Buffer.from('anything'), other); }));
  assert.equal(byName(result).signatures.status, 'fail');
  assert.match(byName(result).signatures.detail, /checksums\.txt does not verify/);
  assert.equal(result.verdict, 'broken');
});

test('a manifest for another tag, or for other checksums, is broken even when its signature is good', async () => {
  const otherTag = await verify(world((p) => { p.manifest.tag = 'v1.2.2'; }));
  assert.match(byName(otherTag).signatures.detail, /release-manifest\.json is for "v1\.2\.2", expected v1\.2\.3/);
  const otherSums = await verify(world((p) => { p.manifest.checksumsSha256 = '0'.repeat(64); }));
  assert.match(byName(otherSums).signatures.detail, /checksumsSha256 is 0{64}, but checksums\.txt hashes to /);
});

test('a tag on a commit other than the one in the signed manifest is broken', async () => {
  const result = await verify(world((p) => { p.manifest.commit = 'd'.repeat(40); }));
  assert.equal(byName(result).signatures.status, 'ok');
  assert.equal(byName(result).tag.status, 'fail');
  assert.match(byName(result).tag.detail, /points at commit c{40}, but the signed manifest names d{40}/);
});

test('a lightweight tag is broken', async () => {
  const w = world();
  w.routes.set(`${API}/git/ref/tags/${TAG}`, () => json({ ref: `refs/tags/${TAG}`, object: { type: 'commit', sha: COMMIT } }));
  const result = await verify(w);
  assert.equal(byName(result).tag.status, 'fail');
  assert.match(byName(result).tag.detail, /lightweight tag/);
});

test('addon/config.yaml at the tag must carry the released version', async () => {
  const w = world();
  w.routes.set(`${API}/contents/addon/config.yaml?ref=${TAG}`, () => new Response('version: "1.2.2"\n'));
  assert.match(byName(await verify(w))['addon-config'].detail, /has version "1\.2\.2", expected "1\.2\.3"/);
});

test('a floating tag that names another image is broken', async () => {
  const result = await verify(world((p) => { p.floating.agentLatest = imageDigest('previous release'); }));
  const all = statuses(result);
  assert.equal(all['ghcr-agent-floating'], 'fail');
  assert.equal(all['ghcr-agent'], 'ok');
  assert.equal(all['ghcr-agent-lite-floating'], 'ok');
  assert.match(byName(result)['ghcr-agent-floating'].detail, /edgefetch-agent:latest is [0-9a-f]{12}, but :1\.2\.3 is [0-9a-f]{12}/);
});

test('a missing release image waits while the release workflow may still be pushing it, then is broken', async () => {
  const w = world();
  w.routes.set(`https://ghcr.io/v2/bartrumb/edgefetch/manifests/${VERSION}`, notFound);
  w.routes.set(`https://ghcr.io/v2/bartrumb/edgefetch-agent/manifests/${VERSION}-lite`, () =>
    json({ manifests: [{ platform: { os: 'linux', architecture: 'amd64' } }] }, 200, { 'docker-content-digest': imageDigest('lite') }));
  // release.yml publishes the GitHub release one job before it pushes images, so a run in between sees none yet.
  const early = await verify(w, { now: PUBLISHED + 60_000 });
  assert.equal(byName(early)['ghcr-all-in-one'].status, 'pending');
  assert.equal(byName(early)['ghcr-all-in-one-floating'].status, 'pending');
  // An image that exists but lacks an architecture will not fix itself: broken at once.
  assert.equal(byName(early)['ghcr-agent-lite'].status, 'fail');
  assert.match(byName(early)['ghcr-agent-lite'].detail, /has no linux\/arm64 image/);
  const late = byName(await verify(w, { now: PUBLISHED + 2 * HOUR }));
  assert.equal(late['ghcr-all-in-one'].status, 'fail');
  assert.equal(late['ghcr-all-in-one-floating'].status, 'fail');
});

test('an asset GitHub reports no digest for does not count as compared', async () => {
  const w = world();
  const url = [...w.routes.keys()].find((k) => k.endsWith('/releases/latest'));
  const original = w.routes.get(url);
  w.routes.set(url, async (...args) => {
    const body = await (await original(...args)).json();
    for (const asset of body.assets) delete asset.digest;
    return json(body);
  });
  const result = byName(await verify(w));
  assert.equal(result.assets.status, 'fail');
  assert.match(result.assets.detail, /GitHub reports no digest for/);
});

test('the MCP registry must list this version under our exact name', async () => {
  const w = world();
  w.routes.set(REGISTRY, () => json({ servers: [
    { server: { name: 'io.github.bartrumb/edgefetch-fork', version: VERSION } },
    { server: { name: 'io.github.bartrumb/edgefetch', version: '1.2.2' } },
  ] }));
  const result = byName(await verify(w))['mcp-registry'];
  assert.equal(result.status, 'fail');
  assert.match(result.detail, /latest io\.github\.bartrumb\/edgefetch is 1\.2\.2, expected 1\.2\.3/);
  w.routes.set(REGISTRY, () => json({ servers: [] }));
  assert.equal(byName(await verify(w))['mcp-registry'].status, 'fail');
});

// breakDownstream leaves the release itself correct and puts every downstream target one version behind.
function breakDownstream(w) {
  w.routes.set(`https://ghcr.io/v2/bartrumb/edgefetch-addon-amd64/manifests/${VERSION}`, notFound);
  w.routes.set(`https://ghcr.io/v2/bartrumb/edgefetch-addon-aarch64/manifests/${VERSION}`, notFound);
  w.routes.set('https://edgefetch.dev/openapi.json', () => json({ info: { version: '1.2.2' } }));
  w.routes.set(FORMULA, () => new Response(formula('1.2.2', new Map())));
  return w;
}

test('downstream targets that are behind inside their grace period are pending, and the run still exits 0', async () => {
  const result = await verify(breakDownstream(world()), { now: PUBLISHED + HOUR });
  const all = statuses(result);
  for (const name of ['addon-image-amd64', 'addon-image-aarch64', 'site', 'homebrew']) assert.equal(all[name], 'pending', name);
  assert.equal(result.verdict, 'pending');
  assert.match(byName(result).site.detail, /openapi\.json info\.version is "1\.2\.2" \(published 1h00m ago, grace 4h\)$/);
  assert.match(formatReport(result), /\nRELEASE PENDING v1\.2\.3 \(4\): addon-image-amd64 addon-image-aarch64 site homebrew$/);
  assert.deepEqual(formatAnnotations(result).map((l) => l.split(' ')[0]), ['::warning', '::warning', '::warning', '::warning']);
});

test('each downstream target fails once its own grace period has passed', async () => {
  const at = async (hours) => statuses(await verify(breakDownstream(world()), { now: PUBLISHED + hours * HOUR }));
  const pick = (all) => [all['addon-image-amd64'], all.site, all.homebrew];
  assert.deepEqual(pick(await at(3)), ['fail', 'pending', 'pending']);
  assert.deepEqual(pick(await at(5)), ['fail', 'fail', 'pending']);
  assert.deepEqual(pick(await at(9)), ['fail', 'fail', 'fail']);
  const late = await verify(breakDownstream(world()), { now: PUBLISHED + 9 * HOUR });
  assert.equal(late.verdict, 'broken');
  assert.equal(formatAnnotations(late).filter((l) => l.startsWith('::error title=Release v1.2.3 ')).length, 4);
});

test('a Homebrew formula on the right version with a wrong hash is broken at once', async () => {
  const w = world();
  w.routes.set(FORMULA, () => new Response(formula(VERSION, new Map())));
  const result = byName(await verify(w, { now: PUBLISHED + 60_000 })).homebrew;
  assert.equal(result.status, 'fail');
  assert.match(result.detail, /does not match v1\.2\.3's checksums\.txt for: edgefetch_1\.2\.3_darwin_arm64\.tar\.gz/);
  w.routes.set(FORMULA, () => new Response(`class Edgefetch < Formula\n  version "${VERSION}"\nend\n`));
  assert.match(byName(await verify(w)).homebrew.detail, /0 sha256 lines but 0 url\/sha256 pairs/);
});

test('a network error fails its own check, inside the grace period too, and the other checks still run', async () => {
  const w = world();
  w.routes.set('https://edgefetch.dev/openapi.json', () => { throw Object.assign(new TypeError('fetch failed'), { cause: { code: 'ECONNRESET' } }); });
  w.routes.set(`${API}/git/ref/tags/${TAG}`, () => { throw new DOMException('The operation timed out', 'TimeoutError'); });
  w.routes.set(REGISTRY, () => new Response('<html>bad gateway</html>', { status: 502 }));
  w.routes.set(FORMULA, () => new Response('not json', { status: 200 }));
  w.routes.set('https://ghcr.io/token?service=ghcr.io&scope=repository:bartrumb/edgefetch-addon-amd64:pull', () => json({}, 503));
  const result = await verify(w, { now: PUBLISHED + 60_000 });
  const checks = byName(result);
  assert.deepEqual(checks.site, { name: 'site', status: 'fail', detail: 'GET https://edgefetch.dev/openapi.json: ECONNRESET' });
  assert.match(checks.tag.detail, /no answer in 30s$/);
  assert.match(checks['mcp-registry'].detail, /-> HTTP 502$/);
  assert.match(checks['addon-image-amd64'].detail, /ghcr\.io\/token.*-> HTTP 503$/);
  assert.equal(checks['addon-image-amd64'].status, 'fail');
  assert.equal(checks.homebrew.status, 'pending', 'a formula without this version is behind, not an error');
  assert.equal(checks.signatures.status, 'ok');
  assert.equal(checks['addon-image-aarch64'].status, 'ok');
  assert.equal(result.verdict, 'broken');
});

test('when the signed files cannot be downloaded, every check that needs them fails', async () => {
  const w = world();
  w.routes.set(`${DOWNLOADS}/${TAG}/checksums.txt`, () => { throw new TypeError('fetch failed'); });
  const all = statuses(await verify(w));
  for (const name of ['assets', 'signatures', 'tag', 'homebrew']) assert.equal(all[name], 'fail', name);
  assert.equal(all.site, 'ok');
});

test('when the release cannot be read, the run reports one failed check instead of crashing or passing', async () => {
  const w = world();
  w.routes.set(`${API}/releases/latest`, () => { throw new TypeError('fetch failed'); });
  const result = await verify(w);
  assert.equal(result.verdict, 'broken');
  assert.deepEqual(result.checks.map((c) => [c.name, c.status]), [['release', 'fail']]);
  assert.match(formatReport(result), /\nRELEASE BROKEN \(release not found\) \(1\): release$/);

  const missing = world((p) => { p.latestTag = 'v1.2.4'; });
  missing.routes.set(`${API}/releases/tags/${TAG}`, notFound);
  const absent = await verify(missing, { tag: TAG });
  assert.equal(absent.tag, TAG);
  assert.match(absent.checks[0].detail, /releases\/tags\/v1\.2\.3 -> HTTP 404; no other check was run$/);
});

test('a draft or prerelease is broken', async () => {
  assert.match(byName(await verify(world((p) => { p.release.draft = true; }))).release.detail, /still a draft/);
  assert.match(byName(await verify(world((p) => { p.release.prerelease = true; }))).release.detail, /prerelease/);
});

test('an older tag skips the checks that only the latest release can pass, and asks for none of their URLs', async () => {
  const w = world((p) => { p.latestTag = 'v1.2.4'; });
  breakDownstream(w);
  w.routes.set(`https://ghcr.io/v2/bartrumb/edgefetch-agent/manifests/latest`, notFound);
  const result = await verify(w, { tag: TAG, now: PUBLISHED + 60_000, env: { EDGEFETCH_HUB_URL: HUB, EDGEFETCH_HUB_TOKEN: 't' } });
  assert.equal(result.isLatest, false);
  assert.deepEqual(statuses(result), {
    release: 'ok', assets: 'ok', signatures: 'ok', tag: 'ok', 'addon-config': 'ok',
    'ghcr-agent': 'ok', 'ghcr-agent-lite': 'ok', 'ghcr-all-in-one': 'ok',
    'ghcr-agent-floating': 'skipped', 'ghcr-agent-lite-floating': 'skipped', 'ghcr-all-in-one-floating': 'skipped',
    'mcp-registry': 'skipped',
    'addon-image-amd64': 'pending', 'addon-image-aarch64': 'pending',
    site: 'skipped', homebrew: 'skipped', 'worker-nodes': 'skipped',
  });
  assert.equal(byName(result).site.detail, 'v1.2.3 is not the latest release (v1.2.4 is)');
  const asked = w.requests.map((r) => r.url).join('\n');
  assert.doesNotMatch(asked, /edgefetch\.dev|homebrew-tap|modelcontextprotocol|manifests\/(latest|lite)|hub\.example/);
});

test('GITHUB_TOKEN goes to api.github.com and to no other host', async () => {
  const w = world();
  await verify(w, { env: { GITHUB_TOKEN: 'gh-secret' } });
  const withToken = w.requests.filter((r) => JSON.stringify(r.headers).includes('gh-secret'));
  assert.ok(withToken.length >= 4);
  for (const r of withToken) assert.equal(new URL(r.url).hostname, 'api.github.com');
  assert.ok(w.requests.some((r) => new URL(r.url).hostname === 'github.com'));
});

test('--tag must be a plain vX.Y.Z', async () => {
  await assert.rejects(verify(world(), { tag: 'v1.2.3; rm -rf /' }), /--tag expects vX\.Y\.Z/);
  await assert.rejects(verify(world(), { tag: '1.2.3' }), /--tag expects vX\.Y\.Z/);
});

test('the step summary is a table, and annotations cannot be split by text from a response', async () => {
  const w = world();
  w.routes.set('https://edgefetch.dev/.well-known/edgefetch-bot.json', () => json({ version: 'x|y\n::error::injected' }));
  const result = await verify(w, { now: PUBLISHED + 5 * HOUR });
  const summary = formatSummary(result);
  assert.match(summary, /^### RELEASE BROKEN v1\.2\.3 \(1\): site\n\n\| Check \| Status \| Detail \|\n\| --- \| --- \| --- \|\n/);
  assert.equal(summary.split('\n').filter((l) => l.startsWith('| site | FAIL |')).length, 1);
  assert.match(summary, /x\\\\?\|y/);
  const annotations = formatAnnotations(result);
  assert.equal(annotations.length, 1);
  assert.doesNotMatch(annotations[0], /\n/);
  assert.match(annotations[0], /^::error title=Release v1\.2\.3 site::/);
});
