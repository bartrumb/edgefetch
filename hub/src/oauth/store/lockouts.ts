/** Failed-sign-in counters, and the revocations of admin sessions that are kept beside them. */
import { oauthLimits } from '../rules';
import type { OAuthStore } from '../types';
import type { OAuthDb } from './schema';

const MAX_AUTH_FAILURE_BUCKETS = 100; // bounds the table against a flood of made-up addresses

export function lockoutMethods(db: OAuthDb): Pick<OAuthStore, 'checkAuthLockout' | 'recordAuthFailure' | 'clearAuthFailures'> {
  const { sql } = db;

  return {
    checkAuthLockout(bucket, now, maxFailures = oauthLimits().maxFailedLogins) {
      if (bucket.startsWith('revoked_admin:')) {
        const revRow = sql
          .exec<{ expires_at: number }>('SELECT expires_at FROM admin_revocations WHERE key = ?', bucket)
          .toArray()[0];
        if (!revRow || revRow.expires_at <= now) {
          if (revRow) sql.exec('DELETE FROM admin_revocations WHERE key = ?', bucket);
          return { allowed: true, retryAfterSec: 0 };
        }
        return { allowed: false, retryAfterSec: Math.max(1, Math.ceil((revRow.expires_at - now) / 1_000)) };
      }
      const row = sql
        .exec<{ count: number; reset_at: number }>('SELECT count, reset_at FROM auth_failures WHERE bucket = ?', bucket)
        .toArray()[0];
      if (!row || row.reset_at <= now) {
        if (row) sql.exec('DELETE FROM auth_failures WHERE bucket = ?', bucket);
        return { allowed: true, retryAfterSec: 0 };
      }
      if (row.count >= maxFailures) {
        return { allowed: false, retryAfterSec: Math.max(1, Math.ceil((row.reset_at - now) / 1_000)) };
      }
      return { allowed: true, retryAfterSec: 0 };
    },
    recordAuthFailure(bucket, now, windowMs, maxFailures) {
      if (bucket.startsWith('revoked_admin:')) {
        // Dedicated `admin_revocations` table pruned ONLY by `expires_at <= now` (bounded to 4096 entries) so brute-force
        // `auth_failures` buckets can NEVER evict a logged-out admin session revocation!
        sql.exec('DELETE FROM admin_revocations WHERE expires_at <= ?', now);
        sql.exec(
          `DELETE FROM admin_revocations
           WHERE key IN (
             SELECT key FROM admin_revocations ORDER BY expires_at DESC LIMIT -1 OFFSET 4095
           )`,
        );
        const expiresAt = now + windowMs;
        sql.exec('INSERT OR REPLACE INTO admin_revocations (key, expires_at) VALUES (?, ?)', bucket, expiresAt);
        return { allowed: false, retryAfterSec: Math.max(1, Math.ceil(windowMs / 1_000)) };
      }
      sql.exec('DELETE FROM auth_failures WHERE reset_at <= ?', now);
      const row = sql
        .exec<{ count: number; reset_at: number }>('SELECT count, reset_at FROM auth_failures WHERE bucket = ?', bucket)
        .toArray()[0];
      if (!row) {
        // Evict non-locked single-attempt buckets first so IPv6 sprays cannot displace active lockouts.
        sql.exec(
          `DELETE FROM auth_failures
           WHERE bucket IN (
             SELECT bucket FROM auth_failures
             ORDER BY (count >= ?) DESC, reset_at DESC
             LIMIT -1 OFFSET ?
           )`,
          maxFailures,
          MAX_AUTH_FAILURE_BUCKETS - 1,
        );
        sql.exec('INSERT OR REPLACE INTO auth_failures (bucket, count, reset_at) VALUES (?, 1, ?)', bucket, now + windowMs);
        return { allowed: true, retryAfterSec: 0 };
      }
      const nextCount = row.count + 1;
      sql.exec('UPDATE auth_failures SET count = ? WHERE bucket = ?', nextCount, bucket);
      if (nextCount > maxFailures) {
        return { allowed: false, retryAfterSec: Math.max(1, Math.ceil((row.reset_at - now) / 1_000)) };
      }
      return { allowed: true, retryAfterSec: 0 };
    },
    clearAuthFailures(bucket) {
      if (bucket.startsWith('revoked_admin:')) {
        sql.exec('DELETE FROM admin_revocations WHERE key = ?', bucket);
        return;
      }
      sql.exec('DELETE FROM auth_failures WHERE bucket = ?', bucket);
    },
  };
}
