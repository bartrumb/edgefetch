#!/usr/bin/env node
// Prepares the two build outputs the hub Worker needs before `wrangler deploy`:
//   src/edgefetch-core.wasm       the Go engine (cmd/edgefetch-wasm, GOOS=wasip1)
//   src/generated/compiled.json   the compiled YAML site adapters
//
// Full repository checkout (internal/, cmd/ and go.mod beside hub/): builds both from source, exactly as before
// (compile-adapters.mjs + build-wasm.mjs).
//
// Hub-only checkout (the Deploy to Cloudflare button clones just hub/, and the release's edgefetch-hub.tar.gz is
// hub/ alone): there is no Go source to build from, so both files come from the GitHub release matching this hub's
// package.json version. The release's checksums.txt is verified against checksums.txt.sig with the pinned Ed25519
// release key (keys/release-signing-pub.pem, the same key `edgefetch update` trusts), and each file must match its
// signed SHA-256 before it is used. Any failure stops the deploy; nothing unverified is ever deployed.
//
// Environment overrides (for mirrors and tests): EDGEFETCH_RELEASE_BASE_URL (directory holding the release assets)
// and EDGEFETCH_RELEASE_PUBKEY (path to a PEM public key).
import { execFileSync } from 'node:child_process';
import { createHash, createPublicKey, verify } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptsDir = dirname(fileURLToPath(import.meta.url));
const hubRoot = resolve(scriptsDir, '..');
const repoRoot = resolve(hubRoot, '..');
const RELEASE_REPO = 'https://github.com/bartrumb/edgefetch';

export const HUB_RELEASE_ASSETS = [
  { name: 'edgefetch-core.wasm', dest: join('src', 'edgefetch-core.wasm') },
  { name: 'compiled.json', dest: join('src', 'generated', 'compiled.json') },
];

export function isFullRepoCheckout(root = repoRoot) {
  return (
    existsSync(join(root, 'go.mod')) &&
    existsSync(join(root, 'cmd', 'edgefetch-wasm')) &&
    existsSync(join(root, 'internal', 'extract', 'manifests'))
  );
}

/** Parses GoReleaser `checksums.txt` lines (`<sha256>  <file>`) into a Map of file name -> lowercase hex digest. */
export function parseChecksums(text) {
  const out = new Map();
  for (const line of String(text).split(/\r?\n/)) {
    const m = /^([0-9a-fA-F]{64})\s+\*?(\S+)\s*$/.exec(line.trim());
    if (m) out.set(m[2], m[1].toLowerCase());
  }
  return out;
}

/** Verifies an Ed25519 signature (raw 64 bytes, or base64 of them, as `edgefetch update` accepts) over `data`. */
export function verifyEd25519(publicKeyPem, data, rawSig) {
  let sig = Buffer.from(rawSig);
  if (sig.length !== 64) {
    const decoded = Buffer.from(sig.toString('utf8').trim(), 'base64');
    if (decoded.length !== 64) return false;
    sig = decoded;
  }
  const key = createPublicKey(publicKeyPem);
  if (key.asymmetricKeyType !== 'ed25519') return false;
  return verify(null, Buffer.from(data), key, sig);
}

export function sha256Hex(buf) {
  return createHash('sha256').update(buf).digest('hex');
}

async function download(url) {
  const res = await fetch(url, { redirect: 'follow', headers: { 'user-agent': 'edgefetch-hub-deploy' } });
  if (!res.ok) {
    const err = new Error(`GET ${url} -> HTTP ${res.status}`);
    err.status = res.status;
    throw err;
  }
  return Buffer.from(await res.arrayBuffer());
}

export async function fetchVerifiedReleaseAssets({
  root = hubRoot,
  version = JSON.parse(readFileSync(join(hubRoot, 'package.json'), 'utf8')).version,
  baseUrl = process.env.EDGEFETCH_RELEASE_BASE_URL || `${RELEASE_REPO}/releases/download/v${version}`,
  publicKeyPath = process.env.EDGEFETCH_RELEASE_PUBKEY || join(hubRoot, 'keys', 'release-signing-pub.pem'),
  log = console.log,
} = {}) {
  const base = baseUrl.replace(/\/+$/, '');
  const pem = readFileSync(publicKeyPath, 'utf8');
  let checksums;
  let sig;
  let manifestBytes;
  let manifestSig;
  try {
    [checksums, sig, manifestBytes, manifestSig] = await Promise.all([
      download(`${base}/checksums.txt`),
      download(`${base}/checksums.txt.sig`),
      download(`${base}/release-manifest.json`),
      download(`${base}/release-manifest.json.sig`),
    ]);
  } catch (e) {
    throw new Error(
      `Could not download the signed checksums for EdgeFetch v${version} (${e.message}). ` +
        'One-click and no-git deploys need a release that publishes the hub assets (v2.8.37 or later).',
    );
  }
  if (!verifyEd25519(pem, manifestBytes, manifestSig)) {
    throw new Error(`release-manifest.json for v${version} failed Ed25519 verification against ${publicKeyPath}; refusing to deploy.`);
  }
  if (!verifyEd25519(pem, checksums, sig)) {
    throw new Error(`checksums.txt for v${version} failed Ed25519 verification against ${publicKeyPath}; refusing to deploy.`);
  }
  let manifest;
  try {
    manifest = JSON.parse(manifestBytes.toString('utf8'));
  } catch {
    throw new Error(`release-manifest.json for v${version} is not valid JSON; refusing to deploy.`);
  }
  const wantTag = `v${version}`;
  if (manifest?.tag !== wantTag) {
    throw new Error(`release-manifest.json is for ${String(manifest?.tag ?? 'unknown')}, expected ${wantTag}; refusing to deploy.`);
  }
  if (typeof manifest?.checksumsSha256 !== 'string' || manifest.checksumsSha256.toLowerCase() !== sha256Hex(checksums)) {
    throw new Error(`checksums.txt SHA-256 does not match signed release-manifest.json for v${version}; refusing to deploy.`);
  }
  const sums = parseChecksums(checksums.toString('utf8'));
  for (const asset of HUB_RELEASE_ASSETS) {
    const want = sums.get(asset.name);
    if (!want) {
      throw new Error(
        `The signed checksums for v${version} do not list ${asset.name}. ` +
          'One-click and no-git deploys need a release that publishes the hub assets (v2.8.37 or later).',
      );
    }
    const dest = join(root, asset.dest);
    if (existsSync(dest) && sha256Hex(readFileSync(dest)) === want) {
      log(`[prepare-deploy] ${asset.dest} matches the signed v${version} checksum`);
      continue;
    }
    const body = await download(`${base}/${asset.name}`);
    const got = sha256Hex(body);
    if (got !== want) {
      throw new Error(`${asset.name} from v${version} has SHA-256 ${got}, but the signed checksum is ${want}; refusing to deploy.`);
    }
    mkdirSync(dirname(dest), { recursive: true });
    writeFileSync(dest, body);
    log(`[prepare-deploy] ${asset.dest} <- v${version} release (signature and SHA-256 verified)`);
  }
}

async function main() {
  if (isFullRepoCheckout()) {
    execFileSync(process.execPath, [join(scriptsDir, 'compile-adapters.mjs')], { stdio: 'inherit' });
    execFileSync(process.execPath, [join(scriptsDir, 'build-wasm.mjs')], { stdio: 'inherit' });
    return;
  }
  await fetchVerifiedReleaseAssets();
}

// Run only when invoked as the script itself (never when a test bundles this module and imports its helpers).
if (process.argv[1] && resolve(process.argv[1]).replace(/\\/g, '/').endsWith('/scripts/prepare-deploy.mjs')) {
  main().catch((e) => {
    console.error(`[prepare-deploy] ${e.message}`);
    process.exit(1);
  });
}
