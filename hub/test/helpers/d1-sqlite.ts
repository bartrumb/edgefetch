import type { DatabaseSync } from 'node:sqlite';

/** D1's interface over a SQLite database, recording the SQL that ran and the ALTER TABLE errors. */
export function createSqliteD1Tracker(sqlite: DatabaseSync) {
  const executedSql: string[] = [];
  const alterErrors: string[] = [];

  const wrapStmt = (sql: string, boundArgs: unknown[] = []) => ({
    bind: (...args: unknown[]) => wrapStmt(sql, args),
    run: async () => {
      executedSql.push(sql);
      try {
        const stmt = sqlite.prepare(sql);
        const res = stmt.run(...(boundArgs as never[]));
        return { success: true, meta: { rows_written: Number(res.changes ?? 0), size_after: 4096 } };
      } catch (err) {
        if (/^\s*ALTER\s+TABLE/i.test(sql)) {
          alterErrors.push(err instanceof Error ? err.message : String(err));
        }
        throw err;
      }
    },
    first: async <T = Record<string, unknown>>() => {
      executedSql.push(sql);
      const stmt = sqlite.prepare(sql);
      const row = stmt.get(...(boundArgs as never[]));
      return (row ?? null) as T | null;
    },
    all: async <T = Record<string, unknown>>() => {
      executedSql.push(sql);
      const stmt = sqlite.prepare(sql);
      const rows = stmt.all(...(boundArgs as never[]));
      return { success: true, results: rows as T[], meta: { size_after: 4096 } };
    },
  });

  const db = {
    prepare: (sql: string) => wrapStmt(sql),
    batch: async (stmts: Array<{ run: () => Promise<unknown> }>) => Promise.all(stmts.map((s) => s.run())),
  };

  return { db, executedSql, alterErrors };
}
