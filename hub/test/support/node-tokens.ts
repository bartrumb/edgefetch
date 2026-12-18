// Test support: not part of the Worker.
import { type NodeTokenStore, type NodeTokenRow } from '../../src/node-tokens.ts';

/** In-memory store for tests. */
export function createMemoryNodeTokenStore(): NodeTokenStore & { rows: Map<string, NodeTokenRow> } {
  const rows = new Map<string, NodeTokenRow>();
  return {
    rows,
    listNodeTokenRows: () =>
      [...rows.values()].sort((a, b) => a.siteId.localeCompare(b.siteId)).map(({ tokenHash: _h, ...rest }) => rest),
    putNodeTokenRow: (row) => {
      rows.set(row.siteId, row);
    },
    deleteNodeTokenRow: (siteId) => rows.delete(siteId),
    lookupNodeToken: (tokenHash, siteHint) => {
      let matchedSite: string | null = null;
      for (const r of rows.values()) if (r.tokenHash === tokenHash) matchedSite = r.siteId;
      return { matchedSite, hintHasToken: siteHint !== '' && rows.has(siteHint) };
    },
  };
}
