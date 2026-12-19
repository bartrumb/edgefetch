import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

/** The source of the Worker's entry point and every route file. */
export function readRouteSources(srcDir: string): string {
  const routes = readdirSync(join(srcDir, 'routes'), { recursive: true, encoding: 'utf8' })
    .filter((f) => f.endsWith('.ts'))
    .sort()
    .map((f) => join('routes', f));
  return ['index.ts', ...routes].map((f) => readFileSync(join(srcDir, f), 'utf8')).join('\n');
}

export interface DeclaredRoute {
  /** As the OpenAPI document writes it. */
  path: string;
  /** Method, in lower case, to the access it needs. */
  methods: Record<string, string>;
  queryParams: string[];
}

const ID_NAMES: Record<string, string> = {
  '/v1/artifacts': 'blobSha256',
  '/v1/batch/scrape': 'batchId',
  '/v1/agent': 'agentId',
  '/v1/crawl': 'crawlId',
  '/v1/collections': 'collectionId',
  '/v1/catalog': 'catalogId',
};

/** Every route that is declared with `callerRoute` (src/routes/caller-route.ts). */
export function declaredRoutes(source: string): DeclaredRoute[] {
  return source.split(' = callerRoute(\n').slice(1).flatMap((block) => {
    const declared = /^\s*\{\s*path: '([^']+)', methods: \{([^}]*)\}/.exec(block);
    if (!declared) throw new Error(`a route does not start with its path and methods: ${block.slice(0, 120)}`);
    const named = declared[1]!.replace(/^(.*?)\/:id/, (_, parent: string) => `${parent}/{${ID_NAMES[parent] ?? 'id'}}`);
    const methods = Object.fromEntries([...declared[2]!.matchAll(/(\w+): '(\w+)'/g)].map((m) => [m[1]!.toLowerCase(), m[2]!]));
    const handler = block.split('\nexport ')[0]!;
    const queryParams = [...handler.matchAll(/(?:searchParams|query)\.(?:get|getAll)\('(\w+)'\)|(?:number|flag)Param\(\w+(?:\.url)?, '(\w+)'/g)].map((m) => (m[1] ?? m[2])!);
    // `/path(/suffix)?` answers with and without the suffix.
    const suffix = /\(([^)]+)\)\?$/.exec(named);
    const paths = suffix ? [named.slice(0, suffix.index), named.slice(0, suffix.index) + suffix[1]!] : [named];
    return paths.map((path) => ({ path, methods, queryParams }));
  });
}
