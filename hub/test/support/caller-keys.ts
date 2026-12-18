// Test support: not part of the Worker.
import { sameBytes } from '../../src/auth';
import {
  type CallerKeyStoreMethods,
  type CallerKeyRow,
  type CallerKeySummary,
  type CallerKeyEvent,
  type LegacyCallerTokenKind,
  type LegacyCallerTokenUsage,
  CallerKeyUseBuffer,
  type CallerKeyEventKind,
  isDue,
  CALLER_KEY_EVENTS_MAX_READ,
  LEGACY_CALLER_TOKEN_KINDS,
} from '../../src/caller-keys.ts';

// ---------------------------------------------------------------------------------------------------------------
// In-memory backend (tests and the in-process hub)

export function createMemoryCallerKeyMethods(): CallerKeyStoreMethods {
  const keys = new Map<string, CallerKeyRow & Omit<CallerKeySummary, keyof CallerKeyRow>>();
  const events: CallerKeyEvent[] = [];
  const legacy = new Map<LegacyCallerTokenKind, LegacyCallerTokenUsage>();
  const buffer = new CallerKeyUseBuffer();
  const appendEvent = (keyId: string, prefix: string, event: CallerKeyEventKind, at: number, actor: string | null, detail: string | null) => {
    events.push({ id: events.length + 1, keyId, prefix, event, at, actor, detail });
  };
  const summary = (k: CallerKeyRow & Omit<CallerKeySummary, keyof CallerKeyRow>): CallerKeySummary => {
    const { keyHash: _hash, ...rest } = k;
    return buffer.overlay({ ...rest, scopes: [...rest.scopes] });
  };
  return {
    createCallerKey(k) {
      keys.set(k.id, { ...k, scopes: [...k.scopes], lastUsedAt: null, lastUsedRoute: null, useCount: 0, revokedAt: null, revokedBy: null });
      appendEvent(k.id, k.prefix, 'created', k.createdAt, k.createdBy, `name=${k.name}; scopes=${k.scopes.join(',')}`);
    },
    listCallerKeys() {
      return [...keys.values()].sort((a, b) => b.createdAt - a.createdAt).map(summary);
    },
    revokeCallerKey(id, now, actor) {
      const k = keys.get(id);
      if (!k || k.revokedAt !== null) return false;
      k.useCount += buffer.take(id)?.count ?? 0;
      k.revokedAt = now;
      k.revokedBy = actor;
      appendEvent(id, k.prefix, 'revoked', now, actor, null);
      return true;
    },
    renameCallerKey(id, name, now, actor) {
      const k = keys.get(id);
      if (!k) return false;
      if (k.name === name) return true;
      appendEvent(id, k.prefix, 'renamed', now, actor, `${k.name} -> ${name}`);
      k.name = name;
      return true;
    },
    resolveCallerKey(p) {
      let k: (CallerKeyRow & Omit<CallerKeySummary, keyof CallerKeyRow>) | undefined;
      for (const row of keys.values()) {
        if (row.prefix === p.prefix && row.revokedAt === null) k = row;
      }
      if (!k || !sameBytes(p.keyHash, k.keyHash)) return { status: 'invalid' };
      if (!k.scopes.includes(p.scope)) return { status: 'scope_denied', key: summary(k) };
      if (p.countUse) {
        buffer.add(k.id, p.route);
        if (isDue(k.lastUsedAt, p.now)) {
          const pend = buffer.take(k.id);
          if (pend) {
            if (k.lastUsedAt === null) appendEvent(k.id, k.prefix, 'first_use', p.now, null, pend.route);
            k.lastUsedAt = p.now;
            k.lastUsedRoute = pend.route;
            k.useCount += pend.count;
          }
        }
      }
      return { status: 'ok', key: summary(k) };
    },
    listCallerKeyEvents(limit) {
      const n = Math.max(1, Math.min(CALLER_KEY_EVENTS_MAX_READ, Math.floor(limit) || 100));
      return events.slice(-n).reverse().map((e) => ({ ...e }));
    },
    recordLegacyCallerTokenUse(b) {
      const cur = legacy.get(b.kind) ?? { kind: b.kind, lastUsedAt: null, lastUsedRoute: null, useCount: 0 };
      legacy.set(b.kind, { kind: b.kind, lastUsedAt: b.at, lastUsedRoute: b.route, useCount: cur.useCount + b.count });
    },
    listLegacyCallerTokenUsage() {
      return LEGACY_CALLER_TOKEN_KINDS.map(
        (kind) => ({ ...(legacy.get(kind) ?? { kind, lastUsedAt: null, lastUsedRoute: null, useCount: 0 }) }),
      );
    },
  };
}
