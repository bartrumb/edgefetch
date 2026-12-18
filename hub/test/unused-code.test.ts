import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { join, relative, resolve } from 'node:path';
import test from 'node:test';

const hubRoot = process.env.EDGEFETCH_HUB_ROOT || resolve('.');
const repoRoot = resolve(hubRoot, '..');

function files(dir: string, keep: (name: string) => boolean): string[] {
  return readdirSync(dir, { withFileTypes: true, recursive: true })
    .filter((e) => e.isFile() && keep(e.name))
    .map((e) => join(e.parentPath, e.name));
}

// Only whole-line comments: strings in this code contain "/*" and "//".
function withoutComments(source: string): string {
  return source.replace(/^[ \t]*\/\*[\s\S]*?\*\//gm, '').replace(/^[ \t]*\/\/.*$/gm, '');
}

const sources = files(join(hubRoot, 'src'), (n) => n.endsWith('.ts')).map((path) => ({
  path: relative(hubRoot, path).replaceAll('\\', '/'),
  text: withoutComments(readFileSync(path, 'utf8')),
}));

const scripts = files(join(hubRoot, 'scripts'), (n) => n.endsWith('.mjs')).map((p) => readFileSync(p, 'utf8'));

test('every function, class and constant exported from src is used', () => {
  // Test hooks have names ending in ForTests. Commands under scripts/ count as use.
  // Bindings of the Worker itself: Cloudflare loads these by name.
  const entryPoints = new Set(
    [...(sources.find((s) => s.path === 'src/index.ts')?.text ?? '').matchAll(/export \{([^}]*)\}/g)].flatMap((m) =>
      m[1].split(',').map((n) => n.trim()),
    ),
  );
  const uses = new Map<string, number>();
  for (const text of [...sources.map((s) => s.text), ...scripts]) {
    for (const [word] of text.matchAll(/[A-Za-z_$][\w$]*/g)) uses.set(word, (uses.get(word) ?? 0) + 1);
  }
  const unused = sources.flatMap(({ path, text }) =>
    [...text.matchAll(/^export (?:async )?(?:function\*?|class|const|let) ([A-Za-z_$][\w$]*)/gm)]
      .map((m) => m[1])
      .filter((name) => uses.get(name) === 1 && !entryPoints.has(name) && !name.endsWith('ForTests'))
      .map((name) => `${path}: ${name}`),
  );
  assert.deepEqual(unused, [], 'delete these, or move them to test/support if only tests need them');
});

test('every operation of the Go engine has a caller', () => {
  const wasmDir = join(repoRoot, 'cmd', 'edgefetch-wasm');
  const callers = [
    ...sources.map((s) => s.text),
    ...scripts,
    ...files(join(hubRoot, 'test'), (n) => n.endsWith('.ts') && n !== 'unused-code.test.ts').map((p) => readFileSync(p, 'utf8')),
  ].join('\n');
  const operations = files(wasmDir, (n) => n.startsWith('reactor') && !n.endsWith('_test.go')).flatMap((path) =>
    [...readFileSync(path, 'utf8').matchAll(/^\tcase ("[a-z0-9_]+"(?:, "[a-z0-9_]+")*):/gm)].flatMap((m) =>
      [...m[1].matchAll(/"([a-z0-9_]+)"/g)].map((n) => n[1]),
    ),
  );
  assert.ok(operations.length > 100, `found only ${operations.length} operations; has the dispatcher changed shape?`);
  const unused = operations.filter((op) => !new RegExp(`['"\`]${op}['"\`]`).test(callers));
  assert.deepEqual(unused, []);
});

test('every npm package is used', () => {
  const pkg = JSON.parse(readFileSync(join(hubRoot, 'package.json'), 'utf8')) as {
    scripts: Record<string, string>;
    dependencies: Record<string, string>;
    devDependencies: Record<string, string>;
  };
  const tests = files(join(hubRoot, 'test'), (n) => /\.(ts|mjs)$/.test(n)).map((p) => readFileSync(p, 'utf8'));
  const imports = (texts: string[], name: string) =>
    texts.some((t) => [`from '${name}'`, `import('${name}')`, `equire('${name}')`].some((form) => t.includes(form)));

  const runtime = sources.map((s) => s.text);
  assert.deepEqual(Object.keys(pkg.dependencies).filter((name) => !imports(runtime, name)), [], 'src imports none of these');

  // Not imported: command-line tools, and the types that tsconfig.json names.
  const named = `${Object.values(pkg.scripts).join(' ')} ${readFileSync(join(hubRoot, 'tsconfig.json'), 'utf8')}`.split(/[\s"]+/);
  const commands: Record<string, string> = { typescript: 'tsc' };
  const unused = Object.keys(pkg.devDependencies).filter(
    (name) => !imports([...scripts, ...tests], name) && !named.includes(commands[name] ?? name),
  );
  assert.deepEqual(unused, [], 'remove these from devDependencies');
});
