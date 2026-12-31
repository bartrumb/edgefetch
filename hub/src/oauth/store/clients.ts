/** Registered OAuth clients. */
import { oauthLimits } from '../rules';
import type { OAuthStore } from '../types';
import type { OAuthDb } from './schema';

export function clientMethods(db: OAuthDb): Pick<OAuthStore, 'putClient' | 'getClient'> {
  const { ensureMultiUserColumns, sql } = db;

  return {
    putClient(c) {
      ensureMultiUserColumns();
      // Evict only clients outside the 500 newest ungranted clients that have NO active grants or pending codes
      // and are older than pendingClientProtectMs.
      const protectBefore = c.createdAt - oauthLimits().pendingClientProtectMs;
      sql.exec(
        `DELETE FROM oauth_clients
         WHERE client_id IN (
           SELECT old.client_id FROM (
             SELECT oc.client_id, oc.created_at
             FROM oauth_clients oc
             WHERE NOT EXISTS (SELECT 1 FROM oauth_tokens ot WHERE ot.client_id = oc.client_id AND ot.expires_at > ?)
               AND NOT EXISTS (SELECT 1 FROM oauth_codes cd WHERE cd.client_id = oc.client_id AND cd.expires_at > ?)
             ORDER BY oc.created_at DESC
             LIMIT -1 OFFSET 499
           ) old
           WHERE old.created_at <= ?
         )`,
        c.createdAt,
        c.createdAt,
        protectBefore,
      );
      // Hard ceiling for ungranted clients regardless of age so table size remains bounded.
      sql.exec(
        `DELETE FROM oauth_clients
         WHERE client_id IN (
           SELECT oc.client_id
           FROM oauth_clients oc
           WHERE NOT EXISTS (SELECT 1 FROM oauth_tokens ot WHERE ot.client_id = oc.client_id AND ot.expires_at > ?)
             AND NOT EXISTS (SELECT 1 FROM oauth_codes cd WHERE cd.client_id = oc.client_id AND cd.expires_at > ?)
           ORDER BY oc.created_at DESC
           LIMIT -1 OFFSET 4095
         )`,
        c.createdAt,
        c.createdAt,
      );
      const authMethod = c.tokenEndpointAuthMethod === 'client_secret_post' || c.tokenEndpointAuthMethod === 'client_secret_basic'
        ? c.tokenEndpointAuthMethod
        : 'none';
      sql.exec(
        `INSERT OR REPLACE INTO oauth_clients
          (client_id, client_name, redirect_uris_json, token_endpoint_auth_method, client_secret_hash, created_at)
         VALUES (?, ?, ?, ?, ?, ?)`,
        c.clientId,
        c.clientName,
        JSON.stringify(c.redirectUris),
        authMethod,
        authMethod !== 'none' && c.clientSecretHash ? c.clientSecretHash : null,
        c.createdAt,
      );
    },
    getClient(clientId) {
      ensureMultiUserColumns();
      const rows = sql
        .exec<{
          client_id: string;
          client_name: string;
          redirect_uris_json: string;
          token_endpoint_auth_method?: string | null;
          client_secret_hash?: string | null;
          created_at: number;
        }>(
          'SELECT client_id, client_name, redirect_uris_json, token_endpoint_auth_method, client_secret_hash, created_at FROM oauth_clients WHERE client_id = ?',
          clientId,
        )
        .toArray();
      const r = rows[0];
      if (!r) return null;
      const authMethod = r.token_endpoint_auth_method === 'client_secret_post' || r.token_endpoint_auth_method === 'client_secret_basic'
        ? r.token_endpoint_auth_method
        : 'none';
      return {
        clientId: r.client_id,
        clientName: r.client_name,
        redirectUris: JSON.parse(r.redirect_uris_json) as string[],
        ...(authMethod !== 'none' ? { tokenEndpointAuthMethod: authMethod } : {}),
        ...(authMethod !== 'none' && r.client_secret_hash ? { clientSecretHash: r.client_secret_hash } : {}),
        createdAt: r.created_at,
      };
    },
  };
}
