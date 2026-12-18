/** The text of `src/index.ts` and every route module, for tests that check the route code itself. */
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

export function readRouteSources(srcDir: string): string {
  const routes = readdirSync(join(srcDir, 'routes'), { recursive: true, encoding: 'utf8' })
    .filter((f) => f.endsWith('.ts'))
    .sort()
    .map((f) => join('routes', f));
  return ['index.ts', ...routes].map((f) => readFileSync(join(srcDir, f), 'utf8')).join('\n');
}
