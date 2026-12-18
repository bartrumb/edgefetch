/** Builds and starts the Go node that the tests run against (cmd/edgefetch/hub_test_node_test.go). */
import { execFileSync, spawn } from 'node:child_process';
import { join, resolve } from 'node:path';
import { createInterface } from 'node:readline';

const repoRoot = resolve(import.meta.dirname, '../..');

/** @returns {Promise<{url: string, stop: () => void}>} */
export async function startTestNode(dir) {
  const binary = join(dir, process.platform === 'win32' ? 'test-node.exe' : 'test-node');
  execFileSync('go', ['test', '-c', '-o', binary, './cmd/edgefetch'], {
    cwd: repoRoot,
    stdio: 'inherit',
    env: { ...process.env, CGO_ENABLED: '0' },
  });
  const child = spawn(binary, ['-test.run=^TestServeNodeForHubTests$', '-test.timeout=0'], {
    cwd: dir,
    env: { ...process.env, EDGEFETCH_TEST_NODE: '1' },
    stdio: ['pipe', 'pipe', 'inherit'],
  });
  const url = await new Promise((found, failed) => {
    child.once('error', failed);
    child.once('exit', (code) => failed(new Error(`the test node stopped with code ${code}`)));
    createInterface({ input: child.stdout }).on('line', (line) => {
      const m = /^test node: (http:\S+)$/.exec(line);
      if (m) found(m[1]);
    });
  });
  // Its standard input closes with this process too, however that ends.
  return { url, stop: () => child.stdin.end() };
}
