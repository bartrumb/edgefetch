import { createSqliteCallerKeyMethods } from '../../caller-keys';
import type { GitHubAuthEnv } from '../../github-auth';
import type { HubUserRecord, OAuthStore, SqlStorageLike } from '../types';
import { clientMethods } from './clients';
import { codeMethods } from './codes';
import { grantMethods } from './grants';
import { lockoutMethods } from './lockouts';
import { openOAuthDb } from './schema';
import { type AccessTokenLookup, tokenMethods } from './tokens';
import { userMethods } from './users';

/** SQLite-backed `OAuthStore` living inside `AgentHubDO` (requires zero separate KV namespaces). */
export function createSqliteOAuthStore(sql: SqlStorageLike, defaultGitHubAuthEnv?: GitHubAuthEnv): OAuthStore & AccessTokenLookup {
  const db = openOAuthDb(sql, defaultGitHubAuthEnv);
  const { demoteUnapprovedOwnersSqlite } = db;

  return {
    ...clientMethods(db),
    ...codeMethods(db),
    ...tokenMethods(db),
    ...grantMethods(db),
    ...createSqliteCallerKeyMethods(sql),
    ...userMethods(db),
    ...lockoutMethods(db),
    /** Looks the token and its user up in one round trip. */
    resolveMcpAccessToken(params) {
      const token = this.getAccessToken(params.tokenHash, params.now);
      if (!token) return { token: null, user: null };
      const uid = token.userId ?? 'owner';
      if (uid === 'owner') return { token, user: null };
      if (params.pinnedOwnerId) {
        demoteUnapprovedOwnersSqlite(params.pinnedOwnerId);
      }
      const user = (this.getUser!(uid) as HubUserRecord | null) ?? null;
      return { token, user };
    },
  };
}
