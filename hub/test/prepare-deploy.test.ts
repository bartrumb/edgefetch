import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash, generateKeyPairSync, sign } from 'node:crypto';
import { createServer, type Server } from 'node:http';
import { cpSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { test } from 'node:test';

import { fetchVerifiedReleaseAssets, isFullRepoCheckout, parseChecksums } from '../scripts/prepare-deploy.mjs';

const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT ?? '.');

function sha(buf: Buffer): string {
  return createHash('sha256').update(buf).digest('hex');
}

async function serve(files: Map<string, Buffer>): Promise<{ server: Server; base: string }> {
  const server = createServer((req, res) => {
    const body = files.get((req.url ?? '').replace(/^\//, ''));
    if (!body) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200).end(body);
  });
  await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
  const addr = server.address();
  const port = typeof addr === 'object' && addr ? addr.port : 0;
  return { server, base: `http://127.0.0.1:${port}` };
}

test('hub keys/release-signing-pub.pem is the same pinned release key as the repository root', () => {
  const rootKey = resolve(hubRoot, '..', 'keys', 'release-signing-pub.pem');
  assert.ok(existsSync(rootKey), 'root keys/release-signing-pub.pem must exist in a full checkout');
  assert.equal(readFileSync(join(hubRoot, 'keys', 'release-signing-pub.pem'), 'utf8'), readFileSync(rootKey, 'utf8'));
  assert.equal(isFullRepoCheckout(resolve(hubRoot, '..')), true);
  assert.equal(isFullRepoCheckout(hubRoot), false, 'hub/ alone is a hub-only checkout');
});

test('prepare-deploy fetches hub release assets only when signature and SHA-256 verify', async () => {
  const { publicKey, privateKey } = generateKeyPairSync('ed25519');
  const work = mkdtempSync(join(tmpdir(), 'ef-prepare-deploy-'));
  const pubPath = join(work, 'pub.pem');
  writeFileSync(pubPath, publicKey.export({ type: 'spki', format: 'pem' }));
  const wasm = Buffer.from('\0asm-fake-engine-bytes');
  const compiled = Buffer.from('{"version":2,"manifests":[]}\n');
  const checksums = Buffer.from(`${sha(wasm)}  edgefetch-core.wasm\n${sha(compiled)}  compiled.json\n${'0'.repeat(64)}  other.tar.gz\n`);
  const makeManifest = (tag: string, sums: Buffer) =>
    Buffer.from(JSON.stringify({ tag, commit: '00112233'.repeat(5), checksumsSha256: sha(sums) }) + '\n');
  const manifest = makeManifest('v9.9.9', checksums);
  const files = new Map<string, Buffer>([
    ['checksums.txt', checksums],
    ['checksums.txt.sig', sign(null, checksums, privateKey)],
    ['release-manifest.json', manifest],
    ['release-manifest.json.sig', sign(null, manifest, privateKey)],
    ['edgefetch-core.wasm', wasm],
    ['compiled.json', compiled],
  ]);
  const { server, base } = await serve(files);
  const quiet = () => {};
  try {
    assert.equal(parseChecksums(checksums.toString()).get('compiled.json'), sha(compiled));

    const root = join(work, 'ok');
    await fetchVerifiedReleaseAssets({ root, version: '9.9.9', baseUrl: base, publicKeyPath: pubPath, log: quiet });
    assert.deepEqual(readFileSync(join(root, 'src', 'edgefetch-core.wasm')), wasm);
    assert.deepEqual(readFileSync(join(root, 'src', 'generated', 'compiled.json')), compiled);
    // Already-verified files are kept (no re-download needed).
    files.delete('edgefetch-core.wasm');
    await fetchVerifiedReleaseAssets({ root, version: '9.9.9', baseUrl: base, publicKeyPath: pubPath, log: quiet });
    files.set('edgefetch-core.wasm', wasm);

    // A tampered asset is refused and never written.
    files.set('edgefetch-core.wasm', Buffer.from('tampered'));
    const tamperedRoot = join(work, 'tampered');
    await assert.rejects(
      fetchVerifiedReleaseAssets({ root: tamperedRoot, version: '9.9.9', baseUrl: base, publicKeyPath: pubPath, log: quiet }),
      /refusing to deploy/,
    );
    assert.equal(existsSync(join(tamperedRoot, 'src', 'edgefetch-core.wasm')), false);
    files.set('edgefetch-core.wasm', wasm);

    // Checksums signed by any other key are refused.
    const other = generateKeyPairSync('ed25519');
    files.set('checksums.txt.sig', sign(null, checksums, other.privateKey));
    await assert.rejects(
      fetchVerifiedReleaseAssets({ root: join(work, 'badsig'), version: '9.9.9', baseUrl: base, publicKeyPath: pubPath, log: quiet }),
      /failed Ed25519 verification/,
    );
    files.set('checksums.txt.sig', sign(null, checksums, privateKey));

    // A release manifest signed by any other key is refused.
    files.set('release-manifest.json.sig', sign(null, manifest, other.privateKey));
    await assert.rejects(
      fetchVerifiedReleaseAssets({ root: join(work, 'badmanifestsig'), version: '9.9.9', baseUrl: base, publicKeyPath: pubPath, log: quiet }),
      /release-manifest\.json.*failed Ed25519 verification/,
    );
    files.set('release-manifest.json.sig', sign(null, manifest, privateKey));

    // A validly signed manifest for a different tag is refused and writes nothing.
    const olderManifest = makeManifest('v9.9.8', checksums);
    files.set('release-manifest.json', olderManifest);
    files.set('release-manifest.json.sig', sign(null, olderManifest, privateKey));
    const wrongTagRoot = join(work, 'wrongtag');
    await assert.rejects(
      fetchVerifiedReleaseAssets({ root: wrongTagRoot, version: '9.9.9', baseUrl: base, publicKeyPath: pubPath, log: quiet }),
      /expected v9\.9\.9/,
    );
    assert.equal(existsSync(join(wrongTagRoot, 'src', 'edgefetch-core.wasm')), false);

    // A validly signed manifest whose checksumsSha256 does not match the served checksums.txt is refused.
    const otherSums = Buffer.from(`${sha(wasm)}  edgefetch-core.wasm\n${sha(compiled)}  compiled.json\n`);
    const mismatchManifest = makeManifest('v9.9.9', otherSums);
    files.set('release-manifest.json', mismatchManifest);
    files.set('release-manifest.json.sig', sign(null, mismatchManifest, privateKey));
    await assert.rejects(
      fetchVerifiedReleaseAssets({ root: join(work, 'mismatch'), version: '9.9.9', baseUrl: base, publicKeyPath: pubPath, log: quiet }),
      /does not match signed release-manifest\.json/,
    );

    // A release whose signed checksums do not list the hub assets (older than this change) says so.
    const oldSums = Buffer.from(`${'1'.repeat(64)}  edgefetch_9.9.8_linux_amd64.tar.gz\n`);
    const oldSumsManifest = makeManifest('v9.9.8', oldSums);
    files.set('checksums.txt', oldSums);
    files.set('checksums.txt.sig', sign(null, oldSums, privateKey));
    files.set('release-manifest.json', oldSumsManifest);
    files.set('release-manifest.json.sig', sign(null, oldSumsManifest, privateKey));
    await assert.rejects(
      fetchVerifiedReleaseAssets({ root: join(work, 'old'), version: '9.9.8', baseUrl: base, publicKeyPath: pubPath, log: quiet }),
      /v2\.8\.37 or later/,
    );

    // No release at all for this version.
    files.clear();
    await assert.rejects(
      fetchVerifiedReleaseAssets({ root: join(work, 'missing'), version: '9.9.7', baseUrl: base, publicKeyPath: pubPath, log: quiet }),
      /Could not download the signed checksums/,
    );
  } finally {
    server.close();
    rmSync(work, { recursive: true, force: true });
  }
  // The dozen fetch() calls above make V8 tier up undici's WebAssembly HTTP parser on a background thread. On Windows,
  // --test-force-exit exiting while that tier-up is still posting its result aborts the process with
  // `Assertion failed: !(handle->flags & UV_HANDLE_CLOSING), file src\win\async.c` after every test passed (39 of 40
  // standalone runs on Node 24; never with --liftoff-only or --no-liftoff, never after a 100 ms pause). Give it time.
  if (process.platform === 'win32') {
    await new Promise((r) => setTimeout(r, 250));
  }
});

test('standalone hub/ directory bundles src/index.ts with no parent repo files and hub/openapi.json stays in lockstep with docs/openapi.json', async () => {
  const hubOpenApiPath = join(hubRoot, 'openapi.json');
  const docsOpenApiPath = resolve(hubRoot, '..', 'docs', 'openapi.json');
  assert.ok(existsSync(hubOpenApiPath), 'hub/openapi.json must exist for standalone hub/ deploys');
  assert.equal(
    readFileSync(hubOpenApiPath, 'utf8'),
    readFileSync(docsOpenApiPath, 'utf8'),
    'hub/openapi.json must match docs/openapi.json byte-for-byte',
  );

  const work = mkdtempSync(join(tmpdir(), 'ef-standalone-hub-'));
  const isolated = join(work, 'isolated-hub');
  try {
    cpSync(hubRoot, isolated, {
      recursive: true,
      filter: (src) => {
        const norm = src.replace(/\\/g, '/');
        return (
          !norm.includes('/node_modules') &&
          !norm.includes('/test') &&
          !norm.includes('/.wrangler') &&
          !norm.includes('/dist')
        );
      },
    });
    const compiledPath = join(isolated, 'src', 'generated', 'compiled.json');
    if (!existsSync(compiledPath)) {
      writeFileSync(compiledPath, '{"version":2,"manifests":[]}\n');
    }
    const esbuildBin = join(hubRoot, 'node_modules', '.bin', process.platform === 'win32' ? 'esbuild.cmd' : 'esbuild');
    const outFile = join(work, 'worker.mjs');
    execFileSync(
      esbuildBin,
      [
        join(isolated, 'src', 'index.ts'),
        '--bundle',
        '--format=esm',
        '--platform=browser',
        '--conditions=workerd,worker,browser',
        '--external:cloudflare:*',
        '--external:node:*',
        '--external:*.wasm',
        '--external:*.wasm?module',
        '--external:jose',
        '--external:oauth4webapi',
        `--outfile=${outFile}`,
      ],
      { cwd: isolated, stdio: 'pipe', shell: process.platform === 'win32' },
    );
    assert.ok(existsSync(outFile) && readFileSync(outFile).byteLength > 0);
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
});
