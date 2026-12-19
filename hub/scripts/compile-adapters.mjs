#!/usr/bin/env node
/**
 * Reads the YAML of every site adapter and search provider and hands it to cmd/adaptercompile, which checks it and
 * writes the generated files. Every rule about adapters is in Go. Go's standard library has no YAML parser, so reading
 * YAML stays here.
 *
 * `--check` reports generated files that are out of date instead of writing them.
 */
import { spawnSync } from 'node:child_process';
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { gzipSync } from 'node:zlib';
import { isAlias, isMap, isScalar, isSeq, LineCounter, parseDocument } from 'yaml';

const scriptDir = dirname(fileURLToPath(import.meta.url));
const hubRoot = resolve(process.env.EDGEFETCH_HUB_ROOT ?? join(scriptDir, '..'));
const repoRoot = resolve(hubRoot, '..');

/**
 * Parses one YAML file. Throws on syntax errors and on YAML features that could make the file mean something else than
 * it seems to: aliases, anchors, tags, merge keys and keys outside printable ASCII.
 */
export function parseYaml(text, label) {
  const lines = new LineCounter();
  const doc = parseDocument(String(text), { maxAliasCount: 0, merge: false, uniqueKeys: true, schema: 'core', lineCounter: lines });
  const at = (offset) => {
    const { line, col } = lines.linePos(offset);
    return [line, col];
  };
  const fail = (offset, message) => {
    throw new Error(`${label}:${at(offset).join(':')}: ${message}`);
  };
  if (doc.errors.length > 0) fail(doc.errors[0].pos[0], `YAML syntax error: ${doc.errors[0].message}`);

  // Path of each value ("routes[0].twin") → line and column of its key, then of the value itself.
  const positions = {};
  const walk = (node, path, keyOffset) => {
    if (!node) return;
    const offset = node.range?.[0] ?? keyOffset ?? 0;
    if (isAlias(node)) fail(offset, 'YAML alias (*alias) is forbidden');
    if (node.anchor) fail(offset, `YAML anchor (&${node.anchor}) is forbidden`);
    if (node.tag) fail(offset, `explicit YAML tag (${node.tag}) is forbidden`);
    if (path) positions[path] = [...at(keyOffset ?? offset), ...at(offset)];
    if (isSeq(node)) node.items.forEach((item, i) => walk(item, `${path}[${i}]`));
    if (!isMap(node)) return;
    for (const { key, value } of node.items) {
      const start = key?.range?.[0] ?? offset;
      const name = isScalar(key) ? String(key.value ?? '') : '';
      if (name === '<<') fail(start, 'YAML merge key (<<) is forbidden');
      if (!/^[\x20-\x7e]+$/.test(name)) fail(start, `non-ASCII YAML key "${name}" is forbidden`);
      if (key.anchor || key.tag) fail(start, 'YAML anchor or tag on a key is forbidden');
      walk(value, path ? `${path}.${name}` : name, start);
    }
  };
  walk(doc.contents, '');
  return { manifest: doc.toJS({ maxAliasCount: 0 }), positions };
}

const names = (dir, keep) => (existsSync(dir) ? readdirSync(dir, { withFileTypes: true }).filter(keep).map((e) => e.name).sort() : []);
const isDir = (e) => e.isDirectory();
const isYaml = (e) => /\.ya?ml$/.test(e.name);

/** Lists every adapter.yaml, and the manifests that sit directly in internal/extract/manifests. */
export function findAdapterFiles(root = repoRoot) {
  const extract = join(root, 'internal', 'extract');
  const files = [];
  for (const category of names(join(extract, 'adapters'), isDir)) {
    for (const id of names(join(extract, 'adapters', category), isDir)) {
      const label = `adapters/${category}/${id}/adapter.yaml`;
      if (existsSync(join(extract, label))) files.push({ label, path: `internal/extract/${label}`, category, id });
    }
  }
  for (const label of names(join(extract, 'manifests'), isYaml)) files.push({ label, path: `internal/extract/manifests/${label}` });
  return files;
}

function findProviderFiles(root) {
  const dir = 'internal/websearch/providers';
  return names(join(root, dir), isYaml).map((label) => ({ label, path: `${dir}/${label}` }));
}

/** Runs cmd/adaptercompile. Throws with its messages when a manifest is wrong or a generated file is out of date. */
function runGo(args, input) {
  // Tests compile a repository without Go code, or run a bundled copy of this file from a temporary directory.
  const module = [resolve(scriptDir, '..', '..'), repoRoot, resolve('..')].find((dir) => existsSync(join(dir, 'go.mod')));
  if (!module) throw new Error('Compiling adapters needs a checkout of the whole repository: there is no go.mod.');
  const go = spawnSync('go', ['run', './cmd/adaptercompile', '-root', repoRoot, ...args], {
    cwd: module,
    input: input && JSON.stringify(input),
    encoding: 'utf8',
    maxBuffer: 64 << 20,
  });
  if (go.error?.code === 'ENOENT') throw new Error('Compiling adapters needs Go (https://go.dev/dl/), and no `go` command was found.');
  if (go.error) throw go.error;
  if (go.status !== 0) throw new Error(go.stderr.replace(/\nexit status \d+\s*$/, '').trim());
  return go.stdout.trim();
}

/**
 * Checks manifests without writing anything. Each file has `label`, `path` and `text` (its YAML), and for an adapter
 * in its own directory also `category` and `id`. Throws with every problem found.
 */
export function checkAdapters(files) {
  runGo([], { adapters: files.map(({ text, ...file }) => ({ ...file, ...parseYaml(text, file.label) })), validateOnly: true });
}

/** Returns what the domain rules make of a host: `registrable` domain, `sharedHosting`, and the `wildcards` covering it. */
export function describeHost(host) {
  return JSON.parse(runGo(['-host', host]));
}

/** Keeps compiled.json.gz, which Go programs embed, equal to compiled.json. */
function refreshGzip(check) {
  const path = join(repoRoot, 'internal', 'extract', 'manifests', 'compiled.json');
  const gz = gzipSync(readFileSync(path, 'utf8').replace(/\r\n/g, '\n'), { level: 9 });
  gz[9] = 255; // "unknown" operating system, so that every system writes the same bytes
  if (existsSync(`${path}.gz`) && readFileSync(`${path}.gz`).equals(gz)) return;
  if (check) throw new Error('internal/extract/manifests/compiled.json.gz is out of date. Run: npm run adapter:compile');
  writeFileSync(`${path}.gz`, gz);
}

function main() {
  const check = process.argv.includes('--check');
  const problems = [];
  const read = (file) => {
    try {
      return { ...file, ...parseYaml(readFileSync(join(repoRoot, file.path), 'utf8'), file.label) };
    } catch (err) {
      problems.push(err.message);
      return null;
    }
  };
  const input = { adapters: findAdapterFiles().map(read), providers: findProviderFiles(repoRoot).map(read) };
  if (problems.length > 0) throw new Error(problems.join('\n'));
  if (input.adapters.length === 0) throw new Error('No adapter.yaml found in internal/extract/adapters.');
  const summary = runGo(check ? ['-check'] : [], input);
  refreshGzip(check);
  console.log(summary);
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  try {
    main();
  } catch (err) {
    console.error(err.message);
    process.exit(1);
  }
}
