import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { basename, join, resolve } from 'node:path';

function detectDefaultHubRoot(): string {
  if (process.env.EDGEFETCH_HUB_ROOT) {
    return resolve(process.env.EDGEFETCH_HUB_ROOT);
  }
  const cwd = resolve('.');
  if (existsSync(join(cwd, 'hub', 'package.json')) && existsSync(join(cwd, 'go.mod'))) {
    return join(cwd, 'hub');
  }
  return cwd;
}

const defaultHubRoot = detectDefaultHubRoot();
const defaultRepoRoot = process.env.EDGEFETCH_REPO_ROOT
  ? resolve(process.env.EDGEFETCH_REPO_ROOT)
  : resolve(defaultHubRoot, '..');

/** Where an adapter's YAML lives: `internal/extract/adapters/<category>/<id>/adapter.yaml`. */
export function resolveManifestPath(id: string, repoRoot = defaultRepoRoot): string {
  const adaptersRoot = join(repoRoot, 'internal', 'extract', 'adapters');
  for (const category of readdirSync(adaptersRoot)) {
    const path = join(adaptersRoot, category, id, 'adapter.yaml');
    if (existsSync(path)) return path;
  }
  throw new Error(`no adapter.yaml for ${id}`);
}

/** An adapter's `fixtures/default.json` by adapter id, or any adapter's other fixture by its file name. */
export function resolveAdapterFixturePath(name: string): string {
  const adaptersRoot = join(defaultRepoRoot, 'internal', 'extract', 'adapters');
  const adapterDirs = readdirSync(adaptersRoot, { withFileTypes: true })
    .filter((d) => d.isDirectory() && d.name !== 'all')
    .flatMap((d) => readdirSync(join(adaptersRoot, d.name), { withFileTypes: true }).filter((a) => a.isDirectory()).map((a) => join(adaptersRoot, d.name, a.name)));
  const path =
    adapterDirs.filter((dir) => basename(dir) === name).map((dir) => join(dir, 'fixtures', 'default.json')).find(existsSync) ??
    adapterDirs.map((dir) => join(dir, 'fixtures', `${name}.json`)).find(existsSync);
  if (!path) throw new Error(`no adapter fixture named ${name}`);
  return path;
}

export function readAdapterFixture<T = unknown>(slug: string): T {
  return JSON.parse(readFileSync(resolveAdapterFixturePath(slug), 'utf8')) as T;
}

export interface RecordedFixture {
  adapterId: string;
  mode: 'twin' | 'html';
  allowPageKeyTwins?: boolean;
  inputUrl: string;
  expectedFetchUrl?: string;
  mockPayload: string;
  negativeCases?: Array<{ name: string; status?: number; inputUrl?: string; finalUrl?: string; payload: string }>;
}

const recordedAdaptersDir = join(defaultRepoRoot, 'internal', 'extract', 'adapters');

export function adapterCategories(): string[] {
  return readdirSync(recordedAdaptersDir, { withFileTypes: true })
    .filter((d) => d.isDirectory() && d.name !== 'all')
    .map((d) => d.name)
    .sort();
}

/** Every recorded fixture of the adapters in one category, or in all of them. */
export function recordedFixtures(category?: string): Array<{ file: string; fx: RecordedFixture }> {
  const out: Array<{ file: string; fx: RecordedFixture }> = [];
  for (const cat of category ? [category] : adapterCategories()) {
    for (const id of readdirSync(join(recordedAdaptersDir, cat)).sort()) {
      const dir = join(recordedAdaptersDir, cat, id, 'fixtures');
      // mediawiki and jsr-io only tidy Markdown, so they have no recorded pages.
      if (!existsSync(dir)) continue;
      for (const name of readdirSync(dir).filter((n) => n.endsWith('.json')).sort()) {
        out.push({ file: `${id}/${name}`, fx: JSON.parse(readFileSync(join(dir, name), 'utf8')) as RecordedFixture });
      }
    }
  }
  return out;
}
