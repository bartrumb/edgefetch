// Test support: not part of the Worker.
import {
  type ActivityStore,
  type HubEventRecord,
  type McpClientActivity,
  MAX_SECURITY_RING_EVENTS,
  MAX_INFO_RING_EVENTS,
  MAX_RING_EVENTS,
} from '../../src/activity-log.ts';

export function createMemoryActivityStore(): ActivityStore {
  let seq = 0;
  const events: HubEventRecord[] = [];
  const mcpMap = new Map<string, McpClientActivity>();

  const store: ActivityStore = {
    recordEvent(input) {
      events.unshift({
        id: ++seq,
        ts: input.ts ?? Date.now(),
        level: input.level,
        category: input.category,
        event: input.event,
        summary: input.summary.slice(0, 320),
        details: { ...(input.details ?? {}) },
      });
      // Partition pruning so high-volume info events never evict warn/error security events (H-S1).
      let infoCount = 0;
      let secCount = 0;
      for (let i = 0; i < events.length; ) {
        const isSec = events[i]!.level === 'warn' || events[i]!.level === 'error';
        if (isSec) {
          secCount++;
          if (secCount > MAX_SECURITY_RING_EVENTS) {
            events.splice(i, 1);
            continue;
          }
        } else {
          infoCount++;
          if (infoCount > MAX_INFO_RING_EVENTS) {
            events.splice(i, 1);
            continue;
          }
        }
        i++;
      }
    },
    recordEvents(inputs) {
      for (const ev of inputs) {
        store.recordEvent(ev);
      }
    },
    listEvents(limit = 120) {
      return events.slice(0, Math.min(MAX_RING_EVENTS, Math.max(1, limit)));
    },
    listPortalEvents(maxWarnError = 75, maxInfo = 75) {
      const secCap = Math.max(1, Math.min(MAX_SECURITY_RING_EVENTS, Math.floor(maxWarnError)));
      const infoCap = Math.max(1, Math.min(MAX_INFO_RING_EVENTS, Math.floor(maxInfo)));
      const secOut: HubEventRecord[] = [];
      const infoOut: HubEventRecord[] = [];
      for (const ev of events) {
        if (ev.level === 'warn' || ev.level === 'error') {
          if (secOut.length < secCap) secOut.push(ev);
        } else if (infoOut.length < infoCap) {
          infoOut.push(ev);
        }
        if (secOut.length >= secCap && infoOut.length >= infoCap) break;
      }
      return [...secOut, ...infoOut].sort((a, b) => b.id - a.id);
    },
    clearEvents() {
      events.length = 0;
    },
    recordMcpCall({ principal, authType, userAgent, method, now = Date.now() }) {
      const prev = mcpMap.get(principal);
      mcpMap.set(principal, {
        principal,
        authType,
        userAgent: (userAgent || 'unknown').slice(0, 120),
        calls: (prev?.calls ?? 0) + 1,
        lastMethod: method.slice(0, 80),
        lastSeenAt: now,
      });
    },
    recordMcpTurn(params) {
      store.recordMcpCall(params);
      if (params.event) {
        store.recordEvent(params.event);
      }
    },
    listMcpClients() {
      return [...mcpMap.values()].sort((a, b) => b.lastSeenAt - a.lastSeenAt);
    },
  };
  return store;
}
