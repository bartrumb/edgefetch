/** Brings the tables of the META database up to date while the Worker runs. */

interface SchemaDb {
  prepare(query: string): { all<T>(): Promise<{ results?: T[] }>; run(): Promise<unknown> };
}

/** The tables that each database is known to have in their present form. */
const upToDate = new WeakMap<object, Set<string>>();

/**
 * Creates a table if it is missing, then adds the columns and the index it lacks. Returns the columns it tried to add.
 * A table is checked once per Worker instance. If a step fails, the next call checks the table again.
 *
 * The columns are read first because a failed `ALTER TABLE` shows up as an error in the Worker's traces. If they cannot
 * be read, every column is tried.
 */
export async function ensureTable(
  db: SchemaDb,
  table: string,
  want: { create?: string; columns?: ReadonlyArray<{ column: string; alterSql: string }>; index?: string },
): Promise<string[]> {
  const known = upToDate.get(db) ?? new Set<string>();
  upToDate.set(db, known);
  const form = [
    table,
    want.create ? '+c' : '',
    want.index ? '+i' : '',
    ...(want.columns ?? []).map((c) => c.column.toLowerCase()),
  ].join(' ');
  if (known.has(form)) return [];

  let failed = false;
  const run = (sql: string) =>
    db.prepare(sql).run().catch(() => {
      failed = true;
    });

  if (want.create) await run(want.create);
  const added: string[] = [];
  if (want.columns) {
    const info = await db.prepare(`PRAGMA table_info(${table})`).all<{ name: string }>().catch(() => null);
    const has = new Set(info?.results?.map((c) => c.name.toLowerCase()));
    for (const { column, alterSql } of want.columns) {
      if (has.has(column.toLowerCase())) continue;
      await run(alterSql);
      added.push(column);
    }
  }
  if (want.index) await run(want.index);
  if (!failed) known.add(form);
  return added;
}
