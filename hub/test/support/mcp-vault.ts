// Test support: not part of the Worker.
import {
  type McpVaultStore,
  type StoredMcpServerRow,
  type PendingMcpOAuthStateRow,
  isValidMcpConnectorSlug,
  filterSafeCachedMcpTools,
  MAX_VAULT_SERVERS_PER_USER,
  MCP_OAUTH_STATE_TTL_MS,
  MAX_PENDING_OAUTH_STATES_PER_USER,
} from '../../src/mcp-vault.ts';

export function createMemoryMcpVaultStore(): McpVaultStore {
  const servers = new Map<string, StoredMcpServerRow>();
  const states = new Map<string, PendingMcpOAuthStateRow>();
  const keyOf = (u: string, s: string) => `${u.trim() || 'owner'}|${s.trim().toLowerCase()}`;

  return {
    listServers(userId) {
      const uid = userId.trim() || 'owner';
      return [...servers.values()]
        .filter((s) => s.userId === uid)
        .sort((a, b) => b.updatedAt - a.updatedAt)
        .map((s) => structuredClone(s));
    },
    getServer(userId, slugOrId) {
      const uid = userId.trim() || 'owner';
      const needle = slugOrId.trim().toLowerCase();
      if (!needle || needle.includes('__')) return null;
      const direct = servers.get(keyOf(uid, needle));
      if (direct) return structuredClone(direct);
      for (const s of servers.values()) {
        if (s.userId === uid && (s.slug.toLowerCase() === needle || s.id.toLowerCase() === needle)) {
          return structuredClone(s);
        }
      }
      return null;
    },
    upsertServer(row) {
      const uid = row.userId.trim() || 'owner';
      const cleanSlug = row.slug.trim().toLowerCase();
      if (!isValidMcpConnectorSlug(cleanSlug)) {
        throw new Error(`Invalid MCP connector slug "${row.slug}": must match /^[a-z0-9][a-z0-9_-]{0,47}$/ without "__"`);
      }
      const safeTools = filterSafeCachedMcpTools(row.cachedTools);
      const safeToolCount = Array.isArray(row.cachedTools) && row.cachedTools.length > 0 ? safeTools.length : row.toolCount;
      const secretVersion =
        typeof row.secretVersion === 'number' && Number.isInteger(row.secretVersion) && row.secretVersion >= 1
          ? row.secretVersion
          : 1;
      const userRows = [...servers.entries()].filter(([, v]) => v.userId === uid && v.slug.toLowerCase() !== cleanSlug);
      if (userRows.length >= MAX_VAULT_SERVERS_PER_USER) {
        userRows.sort((a, b) => a[1].updatedAt - b[1].updatedAt);
        for (let i = 0; i <= userRows.length - MAX_VAULT_SERVERS_PER_USER; i++) {
          servers.delete(userRows[i]![0]);
        }
      }
      servers.set(
        keyOf(uid, cleanSlug),
        structuredClone({ ...row, slug: cleanSlug, userId: uid, secretVersion, cachedTools: safeTools, toolCount: safeToolCount }),
      );
    },
    resealServerSecret(p) {
      const uid = p.userId.trim() || 'owner';
      if (!p.expectedEncryptedCredentials || typeof p.expectedEncryptedCredentials !== 'string') {
        return false;
      }
      for (const [k, s] of servers.entries()) {
        if (
          s.id === p.id &&
          s.userId === uid &&
          s.encryptedCredentials === p.expectedEncryptedCredentials &&
          (s.secretVersion ?? 1) <= p.secretVersion
        ) {
          servers.set(k, {
            ...s,
            encryptedCredentials: p.encryptedCredentials,
            secretVersion: p.secretVersion,
            updatedAt: p.updatedAt,
          });
          return true;
        }
      }
      return false;
    },
    deleteServer(userId, slug) {
      return servers.delete(keyOf(userId, slug));
    },
    putOAuthState(row) {
      const uid = row.userId.trim() || 'owner';
      const approxNow = row.expiresAt - MCP_OAUTH_STATE_TTL_MS;
      for (const [k, v] of states.entries()) {
        if (v.expiresAt <= approxNow) states.delete(k);
      }
      const userStates = [...states.entries()].filter(([, v]) => v.userId === uid);
      if (userStates.length >= MAX_PENDING_OAUTH_STATES_PER_USER) {
        userStates.sort((a, b) => a[1].expiresAt - b[1].expiresAt);
        for (let i = 0; i <= userStates.length - MAX_PENDING_OAUTH_STATES_PER_USER; i++) {
          states.delete(userStates[i]![0]);
        }
      }
      states.set(row.stateHash, structuredClone({ ...row, userId: uid }));
    },
    consumeOAuthState(stateHash, userId, now) {
      const uid = userId.trim() || 'owner';
      for (const [k, v] of states.entries()) {
        if (v.expiresAt <= now) states.delete(k);
      }
      const hit = states.get(stateHash);
      if (!hit || hit.userId !== uid) return null;
      states.delete(stateHash);
      if (hit.expiresAt <= now) return null;
      return structuredClone(hit);
    },
  };
}
