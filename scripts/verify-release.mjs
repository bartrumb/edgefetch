#!/usr/bin/env node
// Post-release check: confirms that a published release, and everything built from it, is what the tag promised.
//
//   node scripts/verify-release.mjs [--tag vX.Y.Z] [--json]
//
// Without --tag it checks the latest published release of bartrumb/edgefetch. A green release.yml run only says the
// jobs exited 0; it does not say the floating image tags moved, the registry entry changed, or that the site, the
// Homebrew tap and the worker nodes followed. This reads the public results and prints one line per check:
//
//   core (wrong means FAIL at once): the release and its assets, the Ed25519 signatures over checksums.txt and
//     release-manifest.json, the annotated tag's commit, addon/config.yaml at the tag, the GHCR images and (for the
//     latest release) their floating tags, and the MCP registry entry.
//   downstream (behind means `wait` until the grace period since publication ends, then FAIL): the add-on images
//     (2 h), edgefetch.dev (4 h), the Homebrew tap (8 h) and the connected worker nodes (24 h).
//
// Every request is an unauthenticated public GET, with two exceptions: GITHUB_TOKEN, when set, is sent to
// api.github.com only (rate limits), and the worker-node check runs only when EDGEFETCH_HUB_URL and
// EDGEFETCH_HUB_TOKEN are both set (GET <hub>/agents needs an owner token or an `admin-read` caller key).
// Exit status: 1 when any check failed, otherwise 0. Run by .github/workflows/verify-release.yml.
// Tests: `node --test scripts/verify-release.test.mjs`.

import { appendFileSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { parseChecksums, sha256Hex, verifyEd25519 } from '../hub/scripts/prepare-deploy.mjs';

const repoRoot = join(dirname(fileURLToPath(import.meta.url)), '..');

const REPO = 'bartrumb/edgefetch';
const API = `https://api.github.com/repos/${REPO}`;
const DOWNLOADS = `https://github.com/${REPO}/releases/download`;
const REGISTRY_NAME = 'io.github.bartrumb/edgefetch';
const REGISTRY_URL = `https://registry.modelcontextprotocol.io/v0/servers?search=${REGISTRY_NAME}&version=latest`;
const SITE = 'https://edgefetch.dev';
const FORMULA_URL = 'https://raw.githubusercontent.com/bartrumb/homebrew-tap/HEAD/Formula/edgefetch.rb';
const REQUEST_TIMEOUT_MS = 30_000;
const HOUR_MS = 3_600_000;

export const TAG_RE = /^v(\d+\.\d+\.\d+)$/;
// `publish` covers the images and registry entry: release.yml publishes the GitHub release one job before it pushes
// them, so a run that starts in between must wait, not report a broken release.
export const GRACE_HOURS = { publish: 1, addon: 2, site: 4, homebrew: 8, nodes: 24 };
// The archives Formula/edgefetch.rb installs from; a formula missing one of them leaves that platform uninstallable.
const HOMEBREW_TARGETS = ['darwin_arm64', 'darwin_amd64', 'linux_arm64', 'linux_amd64'];

// Assets release.yml uploads beside the GoReleaser archives. The first four are the signed index and cannot list
// themselves; the last three are `checksum.extra_files` in .github/goreleaser.yaml, so checksums.txt must list them.
const SIGNED_INDEX_ASSETS = ['checksums.txt', 'checksums.txt.sig', 'release-manifest.json', 'release-manifest.json.sig'];
const HUB_DEPLOY_ASSETS = ['compiled.json', 'edgefetch-core.wasm', 'edgefetch-hub.tar.gz'];
// The build matrix of .github/goreleaser.yaml (goos x goarch minus its `ignore` list); windows archives are zip.
const ARCHIVE_TARGETS = [
  'darwin_amd64', 'darwin_arm64', 'freebsd_amd64', 'freebsd_arm64', 'linux_amd64', 'linux_arm', 'linux_arm64',
  'linux_mipsle', 'windows_amd64', 'windows_arm64',
];
// release.yml pushes each versioned image together with a floating tag; both must name the same manifest.
const IMAGES = [
  { check: 'ghcr-agent', repo: 'edgefetch-agent', suffix: '', floating: 'latest' },
  { check: 'ghcr-agent-lite', repo: 'edgefetch-agent', suffix: '-lite', floating: 'lite' },
  { check: 'ghcr-all-in-one', repo: 'edgefetch', suffix: '', floating: 'latest' },
];
const IMAGE_PLATFORMS = ['linux/amd64', 'linux/arm64'];
const ADDON_ARCHES = ['amd64', 'aarch64'];
const MANIFEST_ACCEPT = [
  'application/vnd.oci.image.index.v1+json',
  'application/vnd.docker.distribution.manifest.list.v2+json',
  'application/vnd.oci.image.manifest.v1+json',
  'application/vnd.docker.distribution.manifest.v2+json',
].join(', ');

export function expectedArchives(version) {
  return ARCHIVE_TARGETS.map((t) => `edgefetch_${version}_${t}.${t.startsWith('windows_') ? 'zip' : 'tar.gz'}`);
}

const ok = (detail) => ({ status: 'ok', detail });
const fail = (detail) => ({ status: 'fail', detail });
const skipped = (detail) => ({ status: 'skipped', detail });
const shortDigest = (d) => String(d).replace(/^sha256:/, '').slice(0, 12);

function formatAge(ms) {
  const minutes = Math.max(0, Math.floor(ms / 60_000));
  return minutes < 60 ? `${minutes}m` : `${Math.floor(minutes / 60)}h${String(minutes % 60).padStart(2, '0')}m`;
}

class HttpError extends Error {
  constructor(label, status) {
    super(`${label} -> HTTP ${status}`);
    this.status = status;
  }
}

// createHttp wraps fetch so that every request has a deadline, a failure names what was asked for (`label` replaces
// the URL where the URL is private), and the GitHub token goes to api.github.com and nowhere else.
function createHttp({ fetchImpl, githubToken }) {
  async function request(url, { headers = {}, label, allowStatus = [] } = {}) {
    // A caller that passes its own label is hiding the URL, so the transport's message (which can name the host) is
    // reduced to its error code.
    const hideUrl = label !== undefined;
    label ??= `GET ${url}`;
    const all = { 'user-agent': 'edgefetch-verify-release', ...headers };
    if (new URL(url).hostname === 'api.github.com') {
      all.accept ??= 'application/vnd.github+json';
      all['x-github-api-version'] = '2022-11-28';
      if (githubToken) all.authorization = `Bearer ${githubToken}`;
    }
    let res;
    try {
      res = await fetchImpl(url, { headers: all, redirect: 'follow', signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS) });
    } catch (e) {
      const why = e?.cause?.code || (hideUrl ? e?.name : e?.cause?.message || e?.message) || 'request failed';
      throw new Error(`${label}: ${e?.name === 'TimeoutError' ? `no answer in ${REQUEST_TIMEOUT_MS / 1000}s` : why}`);
    }
    if (!res.ok && !allowStatus.includes(res.status)) {
      await res.body?.cancel().catch(() => {});
      throw new HttpError(label, res.status);
    }
    return res;
  }
  async function read(res, label, how) {
    try {
      return await how(res);
    } catch (e) {
      throw new Error(`${label}: unreadable response (${e?.message || e})`);
    }
  }
  return {
    request,
    json: async (url, opts = {}) => read(await request(url, opts), opts.label ?? `GET ${url}`, (r) => r.json()),
    text: async (url, opts = {}) => read(await request(url, opts), opts.label ?? `GET ${url}`, (r) => r.text()),
    bytes: async (url, opts = {}) =>
      read(await request(url, opts), opts.label ?? `GET ${url}`, async (r) => Buffer.from(await r.arrayBuffer())),
  };
}

// once memoizes an async loader, including its failure, so checks that share a download report the same error.
function once(load) {
  let pending;
  return () => (pending ??= load());
}

/**
 * Runs every check for one release and returns `{ tag, latestTag, isLatest, publishedAt, checks, verdict }`.
 * `fetchImpl`, `publicKeyPem`, `env` and `now` are injectable so the tests run offline with their own signing key.
 */
export async function verifyRelease({
  tag,
  fetchImpl = globalThis.fetch,
  publicKeyPem = readFileSync(join(repoRoot, 'keys', 'release-signing-pub.pem'), 'utf8'),
  env = process.env,
  now = Date.now(),
} = {}) {
  if (tag !== undefined && !TAG_RE.test(tag)) throw new Error(`--tag expects vX.Y.Z (got "${tag}")`);
  const http = createHttp({ fetchImpl, githubToken: env.GITHUB_TOKEN });

  let release;
  let latestTag;
  try {
    const latest = await http.json(`${API}/releases/latest`);
    latestTag = latest?.tag_name;
    if (typeof latestTag !== 'string' || !TAG_RE.test(latestTag)) {
      throw new Error(`the latest release has tag ${JSON.stringify(latestTag)}, expected vX.Y.Z`);
    }
    release = !tag || tag === latestTag ? latest : await http.json(`${API}/releases/tags/${tag}`);
  } catch (e) {
    // Without the release record there is no version and no publication time to check anything else against.
    const checks = [{ name: 'release', ...fail(`${e.message}; no other check was run`) }];
    return { tag: tag ?? null, latestTag: latestTag ?? null, isLatest: false, publishedAt: null, checks, verdict: 'broken' };
  }
  tag ??= latestTag;
  const version = TAG_RE.exec(tag)[1];
  const isLatest = tag === latestTag;
  const publishedMs = Date.parse(release.published_at ?? '');
  const assets = new Map((Array.isArray(release.assets) ? release.assets : []).map((a) => [a.name, a]));

  const latestOnly = (check) => (isLatest ? check() : skipped(`${tag} is not the latest release (${latestTag} is)`));
  // behind reports a downstream target that has not caught up: `pending` inside the grace period, `fail` after it.
  const behind = (graceHours, detail) => {
    if (!Number.isFinite(publishedMs)) return fail(`${detail}; the release has no published_at to measure the grace period from`);
    const age = now - publishedMs;
    const timing = `published ${formatAge(age)} ago, grace ${graceHours}h`;
    return age < graceHours * HOUR_MS ? { status: 'pending', detail: `${detail} (${timing})` } : fail(`${detail} (${timing})`);
  };

  const signedFiles = once(async () => {
    const get = (name) => http.bytes(`${DOWNLOADS}/${tag}/${name}`);
    const [checksums, checksumsSig, manifestBytes, manifestSig] = await Promise.all(SIGNED_INDEX_ASSETS.map(get));
    return { checksums, checksumsSig, manifestBytes, manifestSig, sums: parseChecksums(checksums.toString('utf8')) };
  });
  const releaseManifest = async () => {
    const { manifestBytes } = await signedFiles();
    try {
      return JSON.parse(manifestBytes.toString('utf8'));
    } catch {
      throw new Error('release-manifest.json is not valid JSON');
    }
  };

  const registryTokens = new Map();
  const imageManifests = new Map();
  // imageManifest returns `{ digest, platforms }` for ghcr.io/bartrumb/<repo>:<ref>, or null when the tag does not exist.
  const imageManifest = (repo, ref) => {
    const key = `${repo}:${ref}`;
    if (!imageManifests.has(key)) {
      imageManifests.set(key, (async () => {
        if (!registryTokens.has(repo)) {
          registryTokens.set(repo, http.json(`https://ghcr.io/token?service=ghcr.io&scope=repository:bartrumb/${repo}:pull`));
        }
        const { token } = await registryTokens.get(repo);
        if (typeof token !== 'string' || token === '') throw new Error(`ghcr.io gave no anonymous pull token for bartrumb/${repo}`);
        const url = `https://ghcr.io/v2/bartrumb/${repo}/manifests/${ref}`;
        const res = await http.request(url, { headers: { authorization: `Bearer ${token}`, accept: MANIFEST_ACCEPT }, allowStatus: [404] });
        if (res.status === 404) {
          await res.body?.cancel().catch(() => {});
          return null;
        }
        const body = Buffer.from(await res.arrayBuffer());
        const digest = res.headers.get('docker-content-digest') || `sha256:${sha256Hex(body)}`;
        let platforms = [];
        try {
          const parsed = JSON.parse(body.toString('utf8'));
          platforms = (parsed.manifests ?? []).map((m) => `${m.platform?.os}/${m.platform?.architecture}`);
        } catch {
          throw new Error(`GET ${url}: the manifest is not valid JSON`);
        }
        return { digest, platforms };
      })());
    }
    return imageManifests.get(key);
  };

  const checkRelease = () => {
    if (release.tag_name !== tag) return fail(`the release record is for ${JSON.stringify(release.tag_name)}, expected ${tag}`);
    if (release.draft) return fail(`${tag} is still a draft`);
    if (release.prerelease) return fail(`${tag} is marked as a prerelease`);
    if (!Number.isFinite(publishedMs)) return fail(`${tag} has no published_at`);
    return ok(`${tag} published ${release.published_at}${isLatest ? ', latest' : `, latest is ${latestTag}`}`);
  };

  const checkAssets = async () => {
    const problems = [];
    const missing = [...SIGNED_INDEX_ASSETS, ...HUB_DEPLOY_ASSETS].filter((n) => !assets.has(n));
    if (missing.length > 0) problems.push(`missing assets: ${missing.join(', ')}`);
    const { sums } = await signedFiles();
    const unlisted = [...HUB_DEPLOY_ASSETS, ...expectedArchives(version)].filter((n) => !sums.has(n));
    if (unlisted.length > 0) problems.push(`not in checksums.txt: ${unlisted.join(', ')}`);
    const notUploaded = [...sums.keys()].filter((n) => !assets.has(n));
    if (notUploaded.length > 0) problems.push(`in checksums.txt but not an asset: ${notUploaded.join(', ')}`);
    const unsigned = [...assets.keys()].filter((n) => !sums.has(n) && !SIGNED_INDEX_ASSETS.includes(n));
    if (unsigned.length > 0) problems.push(`assets outside checksums.txt: ${unsigned.join(', ')}`);
    // GitHub reports each asset's own SHA-256; comparing it needs no download of the archives.
    let compared = 0;
    const differing = [];
    const noDigest = [];
    for (const [name, sum] of sums) {
      const digest = assets.get(name)?.digest;
      if (typeof digest !== 'string') {
        noDigest.push(name);
        continue;
      }
      compared++;
      if (digest.toLowerCase() !== `sha256:${sum}`) differing.push(name);
    }
    if (differing.length > 0) problems.push(`asset digest differs from checksums.txt: ${differing.join(', ')}`);
    // An asset with no digest was compared with nothing, so it must not count towards a pass.
    if (noDigest.length > 0) problems.push(`GitHub reports no digest for: ${noDigest.join(', ')}`);
    if (problems.length > 0) return fail(problems.join('; '));
    return ok(`${assets.size} assets; checksums.txt lists ${sums.size} files, ${compared} with matching GitHub asset digests`);
  };

  const checkSignatures = async () => {
    const { checksums, checksumsSig, manifestBytes, manifestSig } = await signedFiles();
    if (!verifyEd25519(publicKeyPem, checksums, checksumsSig)) return fail('checksums.txt does not verify against checksums.txt.sig with the pinned release key');
    if (!verifyEd25519(publicKeyPem, manifestBytes, manifestSig)) return fail('release-manifest.json does not verify against its .sig with the pinned release key');
    const manifest = await releaseManifest();
    if (manifest?.tag !== tag) return fail(`release-manifest.json is for ${JSON.stringify(manifest?.tag)}, expected ${tag}`);
    const want = sha256Hex(checksums);
    if (String(manifest?.checksumsSha256).toLowerCase() !== want) return fail(`release-manifest.json checksumsSha256 is ${manifest?.checksumsSha256}, but checksums.txt hashes to ${want}`);
    return ok(`checksums.txt and release-manifest.json verify with the pinned Ed25519 key; manifest binds ${tag} to checksums ${want.slice(0, 12)}`);
  };

  const checkTag = async () => {
    const ref = await http.json(`${API}/git/ref/tags/${tag}`);
    if (ref?.object?.type !== 'tag') return fail(`${tag} is a lightweight tag (it points at a ${ref?.object?.type}); releases are cut from annotated tags`);
    const tagObject = await http.json(`${API}/git/tags/${ref.object.sha}`);
    if (tagObject?.object?.type !== 'commit') return fail(`annotated tag ${tag} points at a ${tagObject?.object?.type}, expected a commit`);
    const manifest = await releaseManifest();
    if (tagObject.object.sha !== manifest?.commit) return fail(`${tag} points at commit ${tagObject.object.sha}, but the signed manifest names ${manifest?.commit}`);
    return ok(`annotated tag at ${tagObject.object.sha.slice(0, 12)}, the commit in the signed manifest`);
  };

  const checkAddonConfig = async () => {
    const text = await http.text(`${API}/contents/addon/config.yaml?ref=${tag}`, { headers: { accept: 'application/vnd.github.raw+json' } });
    const found = /^version:\s*"([^"]+)"/m.exec(text)?.[1];
    if (found !== version) return fail(`addon/config.yaml at ${tag} has version ${JSON.stringify(found)}, expected "${version}"`);
    return ok(`addon/config.yaml at ${tag} has version "${version}"`);
  };

  const checkImage = async ({ repo, suffix }) => {
    const ref = `${version}${suffix}`;
    const image = await imageManifest(repo, ref);
    if (!image) return behind(GRACE_HOURS.publish, `ghcr.io/bartrumb/${repo}:${ref} does not exist`);
    const lacking = IMAGE_PLATFORMS.filter((p) => !image.platforms.includes(p));
    if (lacking.length > 0) return fail(`ghcr.io/bartrumb/${repo}:${ref} (${shortDigest(image.digest)}) has no ${lacking.join(' or ')} image`);
    return ok(`ghcr.io/bartrumb/${repo}:${ref} ${shortDigest(image.digest)} (${IMAGE_PLATFORMS.join(', ')})`);
  };

  const checkFloating = async ({ repo, suffix, floating }) => {
    const ref = `${version}${suffix}`;
    const [moving, pinned] = await Promise.all([imageManifest(repo, floating), imageManifest(repo, ref)]);
    if (!pinned) return behind(GRACE_HOURS.publish, `ghcr.io/bartrumb/${repo}:${ref} does not exist, so :${floating} cannot match it`);
    if (!moving) return fail(`ghcr.io/bartrumb/${repo}:${floating} does not exist`);
    if (moving.digest !== pinned.digest) return behind(GRACE_HOURS.publish, `ghcr.io/bartrumb/${repo}:${floating} is ${shortDigest(moving.digest)}, but :${ref} is ${shortDigest(pinned.digest)}`);
    return ok(`ghcr.io/bartrumb/${repo}:${floating} == :${ref} (${shortDigest(pinned.digest)})`);
  };

  const checkRegistry = async () => {
    const body = await http.json(REGISTRY_URL);
    // `search` is a substring match, so other servers can come back beside ours.
    const entries = (Array.isArray(body?.servers) ? body.servers : []).filter((s) => s?.server?.name === REGISTRY_NAME);
    if (entries.length === 0) return fail(`the MCP registry lists no ${REGISTRY_NAME}`);
    const found = entries.map((s) => s.server.version);
    if (!found.includes(version)) return behind(GRACE_HOURS.publish, `the MCP registry's latest ${REGISTRY_NAME} is ${found.join(', ')}, expected ${version}`);
    return ok(`${REGISTRY_NAME} latest is ${version}`);
  };

  const checkAddonImage = async (arch) => {
    const name = `ghcr.io/bartrumb/edgefetch-addon-${arch}:${version}`;
    const image = await imageManifest(`edgefetch-addon-${arch}`, version);
    return image ? ok(`${name} ${shortDigest(image.digest)}`) : behind(GRACE_HOURS.addon, `${name} is not published yet`);
  };

  const checkSite = async () => {
    const [openapi, bot] = await Promise.all([http.json(`${SITE}/openapi.json`), http.json(`${SITE}/.well-known/edgefetch-bot.json`)]);
    const seen = { 'openapi.json info.version': openapi?.info?.version, 'edgefetch-bot.json version': bot?.version };
    const stale = Object.entries(seen).filter(([, v]) => v !== version).map(([k, v]) => `${k} is ${JSON.stringify(v)}`);
    if (stale.length > 0) return behind(GRACE_HOURS.site, `edgefetch.dev is not on ${version}: ${stale.join(', ')}`);
    return ok(`edgefetch.dev openapi.json and edgefetch-bot.json report ${version}`);
  };

  const checkHomebrew = async () => {
    const formula = await http.text(FORMULA_URL);
    const found = /^\s*version\s+"([^"]+)"/m.exec(formula)?.[1];
    if (found !== version) return behind(GRACE_HOURS.homebrew, `the Homebrew formula has version ${JSON.stringify(found)}, expected "${version}"`);
    const pairs = [...formula.matchAll(/^\s*url\s+"([^"]+)"\s*\n\s*sha256\s+"([0-9a-fA-F]{64})"/gm)];
    const hashes = formula.match(/^\s*sha256\s+"/gm) ?? [];
    if (pairs.length === 0 || pairs.length !== hashes.length) return fail(`the Homebrew formula has ${hashes.length} sha256 lines but ${pairs.length} url/sha256 pairs`);
    const files = pairs.map(([, url]) => url.slice(url.lastIndexOf('/') + 1));
    const absent = HOMEBREW_TARGETS.map((t) => `edgefetch_${version}_${t}.tar.gz`).filter((f) => !files.includes(f));
    if (absent.length > 0) return fail(`the Homebrew formula has no entry for: ${absent.join(', ')}`);
    const { sums } = await signedFiles();
    const wrong = pairs
      .map(([, url, sha]) => ({ file: url.slice(url.lastIndexOf('/') + 1), url, sha: sha.toLowerCase() }))
      .filter((p) => p.url !== `${DOWNLOADS}/${tag}/${p.file}` || sums.get(p.file) !== p.sha)
      .map((p) => p.file);
    if (wrong.length > 0) return fail(`the Homebrew formula's url or sha256 does not match ${tag}'s checksums.txt for: ${wrong.join(', ')}`);
    return ok(`Formula/edgefetch.rb is ${version}; its ${pairs.length} archives match checksums.txt`);
  };

  const checkNodes = async () => {
    const hubUrl = (env.EDGEFETCH_HUB_URL ?? '').trim();
    const hubToken = (env.EDGEFETCH_HUB_TOKEN ?? '').trim();
    if (!hubUrl || !hubToken) return skipped('set EDGEFETCH_HUB_URL and EDGEFETCH_HUB_TOKEN to check the connected worker nodes');
    // The hub address and the node names are private: they never appear in the output, only counts and versions do.
    const label = 'GET <hub>/agents';
    const body = await http.json(`${hubUrl.replace(/\/+$/, '')}/agents`, { headers: { authorization: `Bearer ${hubToken}` }, label });
    if (!Array.isArray(body?.agents)) throw new Error(`${label}: the response has no agents list`);
    if (body.agents.length === 0) return behind(GRACE_HOURS.nodes, 'no worker node is connected to the hub, so none can be checked');
    const counts = new Map();
    for (const agent of body.agents) {
      const v = typeof agent?.version === 'string' && agent.version !== '' ? agent.version : 'no version';
      counts.set(v, (counts.get(v) ?? 0) + 1);
    }
    const others = [...counts].filter(([v]) => v !== version).map(([v, n]) => `${n} on ${v}`);
    if (others.length > 0) return behind(GRACE_HOURS.nodes, `${counts.get(version) ?? 0} of ${body.agents.length} connected nodes are on ${version}; ${others.join(', ')}`);
    return ok(`all ${body.agents.length} connected nodes report ${version}`);
  };

  const plan = [
    ['release', checkRelease],
    ['assets', checkAssets],
    ['signatures', checkSignatures],
    ['tag', checkTag],
    ['addon-config', checkAddonConfig],
    ...IMAGES.map((image) => [image.check, () => checkImage(image)]),
    ...IMAGES.map((image) => [`${image.check}-floating`, () => latestOnly(() => checkFloating(image))]),
    ['mcp-registry', () => latestOnly(checkRegistry)],
    ...ADDON_ARCHES.map((arch) => [`addon-image-${arch}`, () => checkAddonImage(arch)]),
    ['site', () => latestOnly(checkSite)],
    ['homebrew', () => latestOnly(checkHomebrew)],
    ['worker-nodes', () => latestOnly(checkNodes)],
  ];
  // A thrown error (network failure, timeout, unreadable body) fails its own check and leaves the others running.
  const checks = await Promise.all(
    plan.map(async ([name, check]) => {
      try {
        return { name, ...(await check()) };
      } catch (e) {
        return { name, ...fail(e?.message || String(e)) };
      }
    }),
  );
  return { tag, latestTag, isLatest, publishedAt: release.published_at ?? null, checks, verdict: verdictOf(checks) };
}

export function verdictOf(checks) {
  if (checks.length === 0 || checks.some((c) => c.status === 'fail')) return 'broken';
  return checks.some((c) => c.status === 'pending') ? 'pending' : 'verified';
}

const STATUS_LABEL = { ok: 'ok', pending: 'wait', fail: 'FAIL', skipped: 'skip' };

/** One line per check (`ok    name  detail`, as scripts/release-preflight.sh prints) and the verdict line last. */
export function formatReport({ tag, checks, verdict }) {
  const width = Math.max(...checks.map((c) => c.name.length));
  const lines = checks.map((c) => `${STATUS_LABEL[c.status].padEnd(5)} ${c.name.padEnd(width)}  ${c.detail}`);
  return [...lines, '', verdictLine({ tag, checks, verdict })].join('\n');
}

export function verdictLine({ tag, checks, verdict }) {
  const names = (status) => checks.filter((c) => c.status === status).map((c) => c.name);
  const subject = tag ?? '(release not found)';
  if (verdict === 'verified') return `RELEASE VERIFIED ${subject}`;
  if (verdict === 'pending') return `RELEASE PENDING ${subject} (${names('pending').length}): ${names('pending').join(' ')}`;
  return `RELEASE BROKEN ${subject} (${names('fail').length}): ${names('fail').join(' ')}`;
}

export function formatSummary(result) {
  const cell = (s) => String(s).replace(/\|/g, '\\|').replace(/\r?\n/g, ' ');
  const rows = result.checks.map((c) => `| ${cell(c.name)} | ${STATUS_LABEL[c.status]} | ${cell(c.detail)} |`);
  return [`### ${verdictLine(result)}`, '', '| Check | Status | Detail |', '| --- | --- | --- |', ...rows, ''].join('\n');
}

/** GitHub workflow commands: a warning per pending check and an error per failed one. */
export function formatAnnotations({ tag, checks }) {
  // Workflow commands end at a newline and treat `%` as an escape; `::` inside the title would end it early.
  const data = (s) => String(s).replace(/%/g, '%25').replace(/\r/g, '%0D').replace(/\n/g, '%0A');
  const title = (s) => data(s).replace(/:/g, '%3A').replace(/,/g, '%2C');
  return checks
    .filter((c) => c.status === 'pending' || c.status === 'fail')
    .map((c) => `::${c.status === 'fail' ? 'error' : 'warning'} title=${title(`Release ${tag ?? ''} ${c.name}`)}::${data(c.detail)}`);
}

async function main(argv) {
  let tag;
  let json = false;
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === '--json') json = true;
    else if (argv[i] === '--tag' && argv[i + 1] !== undefined) tag = argv[++i];
    else {
      console.error('usage: node scripts/verify-release.mjs [--tag vX.Y.Z] [--json]');
      return 2;
    }
  }
  const result = await verifyRelease({ tag });
  console.log(json ? JSON.stringify(result, null, 2) : formatReport(result));
  // stderr, so `--json` output stays parseable; the runner reads workflow commands from both streams.
  if (process.env.GITHUB_ACTIONS) for (const line of formatAnnotations(result)) console.error(line);
  if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, `${formatSummary(result)}\n`);
  return result.verdict === 'broken' ? 1 : 0;
}

if (process.argv[1] && resolve(fileURLToPath(import.meta.url)) === resolve(process.argv[1])) {
  main(process.argv.slice(2)).then(
    (code) => {
      process.exitCode = code;
    },
    (err) => {
      console.error(err instanceof Error ? err.message : String(err));
      process.exitCode = 1;
    },
  );
}
