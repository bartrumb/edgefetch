/** Registered OAuth clients. */
import type { OAuthStore } from '../types';
import type { OAuthDb } from './schema';

export function clientMethods(db: OAuthDb): Pick<OAuthStore, 'putClient' | 'getClient'> {
  const { sql } = db;

  return {
    putClient(c) {
      // Evict only clients that have NO active grants or pending authorization codes.
      sql.exec(
        `DELETE FROM oauth_clients
         WHERE client_id IN (
           SELECT oc.client_id
           FROM oauth_clients oc
           WHERE NOT EXISTS (SELECT 1 FROM oauth_tokens ot WHERE ot.client_id = oc.client_id AND ot.expires_at > ?)
             AND NOT EXISTS (SELECT 1 FROM oauth_codes cd WHERE cd.client_id = oc.client_id AND cd.expires_at > ?)
           ORDER BY oc.created_at DESC
           LIMIT -1 OFFSET 499
         )`,
        c.createdAt,
        c.createdAt,
      );
      sql.exec(
        'INSERT OR REPLACE INTO oauth_clients (client_id, client_name, redirect_uris_json, created_at) VALUES (?, ?, ?, ?)',
        c.clientId,
        c.clientName,
        JSON.stringify(c.redirectUris),
        c.createdAt,
      );
    },
    getClient(clientId) {
      const rows = sql
        .exec<{ client_id: string; client_name: string; redirect_uris_json: string; created_at: number }>(
          'SELECT client_id, client_name, redirect_uris_json, created_at FROM oauth_clients WHERE client_id = ?',
          clientId,
        )
        .toArray();
      const r = rows[0];
      if (!r) return null;
      return {
        clientId: r.client_id,
        clientName: r.client_name,
        redirectUris: JSON.parse(r.redirect_uris_json) as string[],
        createdAt: r.created_at,
      };
    },
  };
}
