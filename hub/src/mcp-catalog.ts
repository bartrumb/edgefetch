/** The MCP servers the hub knows by name. The catalogue is in Go (`internal/mcpfed`), shared with the self-hosted hub. */
import { callCoreWasm } from './wasm-bridge';

export interface VendorDirectoryEntry {
  id: string;
  serverId: string;
  slug: string;
  name: string;
  title: string;
  description: string;
  category: string;
  aliases?: string[];
  sources: string[];
  trustTier: 'official';
  untrusted: boolean;
  readOnlyOnly: boolean;
  hasRemote: boolean;
  remotes: Array<{ type: 'streamable-http' | 'sse'; url: string; headers: [] }>;
  packages: [];
  domains: string[];
}

/** Every vendor-run server. */
export function officialVendorDirectory(): VendorDirectoryEntry[] {
  return callCoreWasm<{ entries: VendorDirectoryEntry[] }>('mcp_vendor_directory', {}).entries;
}
