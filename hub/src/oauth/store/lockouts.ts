/** Failed-sign-in counters, and the revocations of admin sessions that are kept beside them. */
import { callCoreWasm } from '../../wasm-bridge';
import { oauthLimits } from '../rules';
import type { OAuthStore } from '../types';
import { type OAuthDb, sqlInt } from './schema';

interface LockoutCheckResult {
  allowed: boolean;
  retryAfterSec: number;
  prune?: boolean;
}

interface LockoutRecordPlan {
  kind: 'revocation' | 'insert_failure' | 'increment_failure' | 'locked';
  revocationOffset?: number;
  failureOffset?: number;
  expiresAt?: number;
  resetAt?: number;
  decision: { allowed: boolean; retryAfterSec: number };
}

export function lockoutMethods(db: OAuthDb): Pick<OAuthStore, 'checkAuthLockout' | 'recordAuthFailure' | 'clearAuthFailures'> {
  const { sql } = db;

  return {
    checkAuthLockout(bucket, now, maxFailures = oauthLimits().maxFailedLogins) {
      const nowInt = sqlInt(now);
      const maxInt = sqlInt(maxFailures);
      if (bucket.startsWith('revoked_admin:')) {
        const revRow = sql
          .exec<{ expires_at: number }>('SELECT expires_at FROM admin_revocations WHERE key = ?', bucket)
          .toArray()[0];
        if (!revRow) return { allowed: true, retryAfterSec: 0 };
        const res = callCoreWasm<LockoutCheckResult>('oauth_lockout_check', {
          revocation: true,
          expiresAt: sqlInt(revRow.expires_at),
          now: nowInt,
          maxFailures: maxInt,
        });
        if (res.prune) sql.exec('DELETE FROM admin_revocations WHERE key = ?', bucket);
        return { allowed: res.allowed, retryAfterSec: res.retryAfterSec };
      }
      const row = sql
        .exec<{ count: number; reset_at: number }>('SELECT count, reset_at FROM auth_failures WHERE bucket = ?', bucket)
        .toArray()[0];
      if (!row) return { allowed: true, retryAfterSec: 0 };
      const res = callCoreWasm<LockoutCheckResult>('oauth_lockout_check', {
        revocation: false,
        count: sqlInt(row.count),
        expiresAt: sqlInt(row.reset_at),
        now: nowInt,
        maxFailures: maxInt,
      });
      if (res.prune) sql.exec('DELETE FROM auth_failures WHERE bucket = ?', bucket);
      return { allowed: res.allowed, retryAfterSec: res.retryAfterSec };
    },
    recordAuthFailure(bucket, now, windowMs, maxFailures) {
      const nowInt = sqlInt(now);
      const windowInt = sqlInt(windowMs);
      const maxInt = sqlInt(maxFailures);
      const isRevocation = bucket.startsWith('revoked_admin:');
      if (!isRevocation) sql.exec('DELETE FROM auth_failures WHERE reset_at <= ?', nowInt);
      const existingRow = isRevocation
        ? null
        : (sql
            .exec<{ count: number; reset_at: number }>('SELECT count, reset_at FROM auth_failures WHERE bucket = ?', bucket)
            .toArray()[0] ?? null);
      const existing = existingRow ? { count: sqlInt(existingRow.count), reset_at: sqlInt(existingRow.reset_at) } : null;
      const plan = callCoreWasm<LockoutRecordPlan>('oauth_lockout_record', {
        bucket,
        now: nowInt,
        windowMs: windowInt,
        maxFailures: maxInt,
        existing,
      });
      if (plan.kind === 'revocation') {
        // Dedicated `admin_revocations` table pruned ONLY by `expires_at <= now` so brute-force
        // `auth_failures` buckets never evict a logged-out admin session revocation.
        sql.exec('DELETE FROM admin_revocations WHERE expires_at <= ?', now);
        sql.exec(
          `DELETE FROM admin_revocations
           WHERE key IN (
             SELECT key FROM admin_revocations ORDER BY expires_at DESC LIMIT -1 OFFSET ?
           )`,
          plan.revocationOffset!,
        );
        sql.exec('INSERT OR REPLACE INTO admin_revocations (key, expires_at) VALUES (?, ?)', bucket, plan.expiresAt!);
        return plan.decision;
      }
      if (plan.kind === 'insert_failure') {
        // Evict non-locked single-attempt buckets first so IPv6 sprays cannot displace active lockouts
        // or the global registration bucket.
        sql.exec(
          `DELETE FROM auth_failures
           WHERE bucket IN (
             SELECT bucket FROM auth_failures
             WHERE bucket != 'reg:__global__'
             ORDER BY (count >= ?) DESC, reset_at DESC
             LIMIT -1 OFFSET ?
           )`,
          maxFailures,
          plan.failureOffset!,
        );
        sql.exec('INSERT OR REPLACE INTO auth_failures (bucket, count, reset_at) VALUES (?, 1, ?)', bucket, plan.resetAt!);
        return plan.decision;
      }
      if (plan.kind === 'increment_failure') {
        sql.exec('UPDATE auth_failures SET count = count + 1 WHERE bucket = ?', bucket);
      }
      return plan.decision;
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
