// Test support: not part of the Worker.
import { callCoreWasm } from '../../src/wasm-bridge';

export function isSharedHostingHostname(hostname: string): boolean {
  if (!hostname || typeof hostname !== 'string') return false;
  return callCoreWasm<{ shared: boolean }>('mcp_reg_is_shared_hosting', { hostname }).shared;
}

export function extractRegistrableDomain(hostname: string): string | null {
  if (!hostname || typeof hostname !== 'string') return null;
  const dom = callCoreWasm<{ domain: string }>('mcp_reg_registrable_domain', { hostname }).domain;
  return dom || null;
}

export function inferAssociatedDomains(_params: {
  name: string;
  title?: string;
  websiteUrl?: string;
  remotes?: ReadonlyArray<{ url: string }>;
}): string[] {
  return callCoreWasm<{ domains: string[] }>('mcp_reg_infer_domains', {}).domains;
}
