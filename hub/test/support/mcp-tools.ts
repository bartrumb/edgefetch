/** The MCP tools in docs/mcp-tools.json, which both hubs list. */
import mcpTools from '../../../docs/mcp-tools.json' with { type: 'json' };

export interface McpToolSchema {
  type: 'object';
  properties: Record<string, Record<string, unknown>>;
  required?: string[];
  additionalProperties?: boolean;
}

export const buildCanonicalMcpToolSchemas = () =>
  structuredClone(mcpTools) as unknown as Array<{ name: string; description: string; annotations: Record<string, unknown>; inputSchema: McpToolSchema }>;

export const MCP_TOOL_SCHEMAS: Record<string, McpToolSchema> = Object.fromEntries(
  buildCanonicalMcpToolSchemas().map((tool) => [tool.name, tool.inputSchema]),
);
