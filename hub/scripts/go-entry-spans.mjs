import { execFileSync } from 'node:child_process';
import { resolve } from 'node:path';

// Line spans are not stored in the committed docs/adapters/INVENTORY.json (they churned on every unrelated Go edit
// and made the inventory conflict between branches). Go owns them: `go run ./cmd/adapterinv --spans-json` resolves
// every entry point with extract.GoEntrySpanResolver. This module only runs that command (once per repo root per
// process) and hands the result to the README `#L` link and adapter:where tooling; it never parses Go itself.

const cache = new Map();

function runSpansCommand(repoRoot) {
  const opts = { cwd: repoRoot, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, stdio: ['ignore', 'pipe', 'inherit'] };
  try {
    return execFileSync('go', ['run', './cmd/adapterinv', '--repo-root', '.', '--spans-json'], opts);
  } catch (nativeErr) {
    // Same fallback as build-wasm.mjs: Windows developer machines may only have Go inside WSL.
    if (process.platform !== 'win32' || nativeErr?.code !== 'ENOENT') throw nativeErr;
    const wslRepo = repoRoot.replace(/\\/g, '/').replace(/^([A-Za-z]):/, (_m, d) => `/mnt/${d.toLowerCase()}`);
    return execFileSync(
      'wsl',
      [
        '-e',
        'bash',
        '-lc',
        `export PATH="/usr/local/go/bin:$HOME/go/bin:$PATH" && cd "${wslRepo}" && go run ./cmd/adapterinv --repo-root . --spans-json`,
      ],
      { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, stdio: ['ignore', 'pipe', 'inherit'] },
    );
  }
}

/**
 * Returns a Map of INVENTORY.json entry-point id -> `{ file, startLine, endLine }`, computed by Go.
 * Throws when Go is unavailable: silently dropping spans would rewrite every README without its `#L` links.
 */
export function loadGoEntrySpans(repoRoot) {
  const key = resolve(repoRoot);
  if (!cache.has(key)) {
    const parsed = JSON.parse(runSpansCommand(key));
    cache.set(key, new Map(Object.entries(parsed.entryPoints ?? {})));
  }
  return cache.get(key);
}
