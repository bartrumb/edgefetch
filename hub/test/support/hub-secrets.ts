// Test support: not part of the Worker.
import { getHubSecretCatalog } from '../../src/hub-secrets.ts';

/** Managed provider-key allowlist (settable). Sourced from Go so the list exists exactly once. */
export function managedSecretNames(): readonly string[] {
  return getHubSecretCatalog().managed;
}

/** Bootstrap names (read-only status, never settable). */
export function bootstrapSecretNames(): readonly string[] {
  return getHubSecretCatalog().bootstrap;
}
