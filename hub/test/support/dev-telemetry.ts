// Test support: not part of the Worker.
import { type HubSettingsStore } from '../../src/dev-telemetry.ts';

export function createMemoryHubSettingsStore(): HubSettingsStore {
  const map = new Map<string, string>();
  return {
    async getSetting(key: string): Promise<string | null> {
      return map.get(key) ?? null;
    },
    async setSetting(key: string, value: string): Promise<void> {
      map.set(key, value);
    },
  };
}
