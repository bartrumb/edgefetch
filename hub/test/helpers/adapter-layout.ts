import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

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

const LEGACY_MANIFEST_STEM_TO_ID: Record<string, string> = {
  bluesky: 'bluesky-thread',
  discourse: 'discourse-topic',
  'greenhouse-lever': 'greenhouse-lever-boards',
  mastodon: 'mastodon-status',
  npm: 'npm-registry',
  pypi: 'pypi-project',
  reddit: 'reddit-thread',
  stackexchange: 'stackexchange-qa',
};

const CANONICAL_ID_TO_LEGACY_STEM: Record<string, string> = {
  'bluesky-thread': 'bluesky',
  'discourse-topic': 'discourse',
  'greenhouse-lever-boards': 'greenhouse-lever',
  'mastodon-status': 'mastodon',
  'npm-registry': 'npm',
  'pypi-project': 'pypi',
  'reddit-thread': 'reddit',
  'stackexchange-qa': 'stackexchange',
};

/**
 * Resolves an adapter YAML manifest path across the unified
 * `internal/extract/adapters/<category>/<id>/adapter.yaml` layout first and
 * falls back to `internal/extract/manifests/<slug>.yaml` during Phase 1.5 coexistence.
 */
export function resolveManifestPath(slug: string, repoRoot = defaultRepoRoot): string {
  const clean = slug.trim().replace(/\.ya?ml$/i, '');
  const canonicalId = LEGACY_MANIFEST_STEM_TO_ID[clean] ?? clean;
  const idCandidates = canonicalId === clean ? [clean] : [canonicalId, clean];

  const adaptersRoot = join(repoRoot, 'internal', 'extract', 'adapters');
  if (existsSync(adaptersRoot)) {
    const categories = readdirSync(adaptersRoot, { withFileTypes: true })
      .filter((d) => d.isDirectory() && d.name !== 'all')
      .map((d) => d.name)
      .sort();
    for (const candId of idCandidates) {
      for (const cat of categories) {
        const cand = join(adaptersRoot, cat, candId, 'adapter.yaml');
        if (existsSync(cand)) {
          return cand;
        }
      }
    }
  }

  const stemCandidates = [clean];
  const legacyStem = CANONICAL_ID_TO_LEGACY_STEM[clean];
  if (legacyStem && !stemCandidates.includes(legacyStem)) {
    stemCandidates.push(legacyStem);
  }
  if (!stemCandidates.includes(canonicalId)) {
    stemCandidates.push(canonicalId);
  }
  const manifestsDir = join(repoRoot, 'internal', 'extract', 'manifests');
  for (const stem of stemCandidates) {
    const cand = join(manifestsDir, `${stem}.yaml`);
    if (existsSync(cand)) {
      return cand;
    }
  }
  return join(manifestsDir, `${clean}.yaml`);
}

/**
 * Resolves an adapter fixture JSON path across the unified
 * `internal/extract/adapters/<category>/<slug>/fixtures/default.json` layout first
 * (including secondary `<slug>.json` fixtures) and falls back to
 * `hub/test/fixtures/adapters/<slug>.json`.
 */
export function resolveAdapterFixturePath(
  slug: string,
  { repoRoot = defaultRepoRoot, hubRoot = defaultHubRoot }: { repoRoot?: string; hubRoot?: string } = {},
): string {
  const clean = slug.trim().replace(/\.json$/i, '');
  const adaptersRoot = join(repoRoot, 'internal', 'extract', 'adapters');

  if (existsSync(adaptersRoot)) {
    const categories = readdirSync(adaptersRoot, { withFileTypes: true })
      .filter((d) => d.isDirectory() && d.name !== 'all')
      .map((d) => d.name)
      .sort();

    for (const cat of categories) {
      const primary = join(adaptersRoot, cat, clean, 'fixtures', 'default.json');
      if (existsSync(primary)) {
        return primary;
      }
    }

    for (const cat of categories) {
      const catDir = join(adaptersRoot, cat);
      for (const idDirent of readdirSync(catDir, { withFileTypes: true })) {
        if (!idDirent.isDirectory()) continue;
        const secondary = join(catDir, idDirent.name, 'fixtures', `${clean}.json`);
        if (existsSync(secondary)) {
          return secondary;
        }
      }
    }
  }

  return join(hubRoot, 'test', 'fixtures', 'adapters', `${clean}.json`);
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
