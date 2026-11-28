/**
 * Official 26-Row Vendor Remote MCP Catalog, Per-Vendor Tool Policy Evaluator,
 * Closed-API Refusal Classifier, Internal-Only Dealer Guard & Public Virtual OAuth Descriptors
 * (`hub/src/mcp-catalog.ts`).
 *
 * Pure zero-circularity catalog & policy module aligned with `spec_catalog.md` §3.
 */

import type { CachedMcpToolSchema } from './mcp-vault';

export interface OfficialVendorSubVendor {
  serverId: string;
  endpoint: string;
  domain: string;
  transport?: 'streamable-http' | 'sse';
}

export interface OfficialVendorRemoteMcpEntry {
  rowNumber: number;
  serverId: string;
  aliases?: readonly string[];
  subVendors?: readonly OfficialVendorSubVendor[];
  displayName: string;
  category: string;
  endpoint: string;
  transport: 'streamable-http' | 'sse';
  authMethod: string;
  domains: readonly string[];
  readOnlyOnly: boolean;
  readOnlyTools: readonly string[];
  writeTools: readonly string[];
  description: string;
}

export interface OfficialVendorDiscoveryEntry {
  id: string;
  serverId: string;
  slug: string;
  name: string;
  title: string;
  description: string;
  category: string;
  aliases?: string[];
  sources: Array<'official-registry'>;
  trustTier: 'official';
  untrusted: false;
  readOnlyOnly: boolean;
  hasRemote: boolean;
  remotes: Array<{
    type: 'streamable-http' | 'sse';
    url: string;
    headers: [];
  }>;
  packages: [];
  domains: string[];
}

/**
 * Exact 26 Official Vendor Remote MCP catalog rows (`spec_catalog.md` §3.2).
 */
export const OFFICIAL_VENDOR_REMOTE_MCPS: readonly OfficialVendorRemoteMcpEntry[] = [
  {
    rowNumber: 1,
    serverId: 'github',
    displayName: 'GitHub',
    category: 'Code',
    endpoint: 'https://api.githubcopilot.com/mcp/',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE / PAT',
    domains: ['github.com', 'api.github.com'],
    readOnlyOnly: false,
    readOnlyTools: [
      'get_file_contents',
      'search_code',
      'list_issues',
      'get_issue',
      'list_pull_requests',
      'get_pull_request',
      'search_repositories',
    ],
    writeTools: ['create_issue', 'create_pull_request', 'push_files', 'merge_pull_request'],
    description: 'Official GitHub Remote MCP for repositories, issues, code search, and pull requests.',
  },
  {
    rowNumber: 2,
    serverId: 'atlassian',
    aliases: ['jira', 'confluence', 'jira-confluence'],
    displayName: 'Atlassian (Jira & Confluence)',
    category: 'Work',
    endpoint: 'https://mcp.atlassian.com/v1/sse',
    transport: 'sse',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['atlassian.net', 'atlassian.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_jira', 'get_jira_issue', 'search_confluence', 'get_confluence_page'],
    writeTools: ['create_jira_issue', 'update_jira_issue', 'create_confluence_page', 'update_confluence_page'],
    description: 'Official Atlassian Remote MCP for Jira issues and Confluence pages.',
  },
  {
    rowNumber: 3,
    serverId: 'notion',
    displayName: 'Notion',
    category: 'Work',
    endpoint: 'https://mcp.notion.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['notion.so', 'notion.site'],
    readOnlyOnly: false,
    readOnlyTools: ['notion-search', 'notion-fetch', 'get_page', 'query_database', 'list_comments'],
    writeTools: ['create_page', 'update_page', 'append_block_children', 'create_comment'],
    description: 'Official Notion Remote MCP for pages, databases, comments, and search.',
  },
  {
    rowNumber: 4,
    serverId: 'linear',
    displayName: 'Linear',
    category: 'Work',
    endpoint: 'https://mcp.linear.app/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['linear.app'],
    readOnlyOnly: false,
    readOnlyTools: [
      'list_issues',
      'list_my_issues',
      'get_issue',
      'list_projects',
      'list_teams',
      'search_documentation',
      'search_issues',
    ],
    writeTools: ['create_issue', 'update_issue', 'create_comment'],
    description: 'Official Linear Remote MCP for issues, projects, teams, and documentation.',
  },
  {
    rowNumber: 5,
    serverId: 'clickup',
    displayName: 'ClickUp',
    category: 'Work',
    endpoint: 'https://mcp.clickup.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['clickup.com'],
    readOnlyOnly: false,
    readOnlyTools: ['get_task', 'search_tasks', 'list_spaces', 'list_lists', 'get_doc'],
    writeTools: ['create_task', 'update_task', 'create_comment'],
    description: 'Official ClickUp Remote MCP for tasks, spaces, lists, and docs.',
  },
  {
    rowNumber: 6,
    serverId: 'asana-monday',
    aliases: ['asana', 'monday'],
    subVendors: [
      { serverId: 'asana', endpoint: 'https://mcp.asana.com/mcp', domain: 'asana.com' },
      { serverId: 'monday', endpoint: 'https://mcp.monday.com/mcp', domain: 'monday.com' },
    ],
    displayName: 'Asana / Monday',
    category: 'Work',
    endpoint: 'https://mcp.asana.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['asana.com', 'monday.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_tasks', 'get_task', 'list_projects', 'list_boards', 'get_item'],
    writeTools: ['create_task', 'update_task', 'create_item', 'update_item'],
    description: 'Official Asana and Monday Remote MCP for tasks, projects, boards, and items.',
  },
  {
    rowNumber: 7,
    serverId: 'slack',
    displayName: 'Slack',
    category: 'Chat',
    endpoint: 'https://mcp.slack.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['slack.com'],
    readOnlyOnly: false,
    readOnlyTools: ['list_channels', 'read_channel_history', 'search_messages', 'get_thread_replies', 'list_users'],
    writeTools: ['post_message', 'reply_thread', 'add_reaction'],
    description: 'Official Slack Remote MCP for channels, message search, threads, and users.',
  },
  {
    rowNumber: 8,
    serverId: 'zoom',
    displayName: 'Zoom',
    category: 'Meetings',
    endpoint: 'https://mcp.zoom.us/mcp/zoom/streamable',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['zoom.us'],
    readOnlyOnly: false,
    readOnlyTools: ['list_meetings', 'get_meeting', 'get_meeting_transcript', 'list_recordings'],
    writeTools: ['create_meeting', 'update_meeting', 'delete_meeting'],
    description: 'Official Zoom Remote MCP for meetings, transcripts, and cloud recordings.',
  },
  {
    rowNumber: 9,
    serverId: 'gmail',
    displayName: 'Gmail',
    category: 'Mail/Docs',
    endpoint: 'https://gmailmcp.googleapis.com/mcp/v1',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE (Google)',
    domains: ['mail.google.com', 'gmail.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_messages', 'get_message', 'get_thread', 'list_labels'],
    writeTools: ['send_message', 'create_draft', 'modify_labels'],
    description: 'Official Gmail Remote MCP for searching messages, threads, and labels.',
  },
  {
    rowNumber: 10,
    serverId: 'google-workspace',
    displayName: 'Google Workspace (Drive & Calendar)',
    category: 'Mail/Docs',
    endpoint: 'https://workspace-mcp.googleapis.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE (Google)',
    domains: ['drive.google.com', 'calendar.google.com', 'docs.google.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_files', 'get_file', 'list_events', 'get_event'],
    writeTools: ['create_file', 'update_file', 'create_event', 'update_event'],
    description: 'Official Google Workspace Remote MCP for Drive files and Calendar events.',
  },
  {
    rowNumber: 11,
    serverId: 'microsoft-365',
    displayName: 'Microsoft 365',
    category: 'Mail/Docs',
    endpoint: 'https://mcp.microsoft365.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE (Entra ID)',
    domains: ['outlook.office.com', 'sharepoint.com', 'teams.microsoft.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_mail', 'get_mail', 'search_sharepoint', 'get_file', 'list_teams_messages'],
    writeTools: ['send_mail', 'post_teams_message', 'upload_file'],
    description: 'Official Microsoft 365 Remote MCP for Outlook mail, SharePoint, and Teams.',
  },
  {
    rowNumber: 12,
    serverId: 'dropbox',
    displayName: 'Dropbox',
    category: 'Files',
    endpoint: 'https://mcp.dropbox.com/claude_app_mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['dropbox.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_files', 'list_folder', 'get_metadata', 'get_file_content'],
    writeTools: ['upload_file', 'create_folder', 'move_file', 'delete_file'],
    description: 'Official Dropbox Remote MCP for file search, folders, metadata, and contents.',
  },
  {
    rowNumber: 13,
    serverId: 'box',
    displayName: 'Box',
    category: 'Files',
    endpoint: 'https://mcp.box.com',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['box.com', 'app.box.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_files', 'get_file', 'list_folder_items', 'ask_box_ai'],
    writeTools: ['upload_file', 'update_file', 'create_folder'],
    description: 'Official Box Remote MCP for files, folders, metadata, and Box AI queries.',
  },
  {
    rowNumber: 14,
    serverId: 'hubspot',
    displayName: 'HubSpot',
    category: 'CRM',
    endpoint: 'https://mcp.hubspot.com/anthropic',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['hubspot.com', 'app.hubspot.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_crm_objects', 'get_crm_object', 'list_properties'],
    writeTools: ['create_crm_object', 'update_crm_object', 'create_engagement'],
    description: 'Official HubSpot Remote MCP for CRM contacts, companies, deals, and properties.',
  },
  {
    rowNumber: 15,
    serverId: 'salesforce',
    displayName: 'Salesforce',
    category: 'CRM',
    endpoint: 'https://mcp.salesforce.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['salesforce.com'],
    readOnlyOnly: false,
    readOnlyTools: ['query_soql', 'search_sosl', 'get_record', 'describe_sobject'],
    writeTools: ['create_record', 'update_record', 'delete_record'],
    description: 'Official Salesforce Remote MCP for SOQL/SOSL queries and SObject records.',
  },
  {
    rowNumber: 16,
    serverId: 'intercom',
    displayName: 'Intercom',
    category: 'Support',
    endpoint: 'https://mcp.intercom.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['intercom.com', 'app.intercom.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_conversations', 'get_conversation', 'search_contacts', 'list_articles'],
    writeTools: ['reply_conversation', 'create_note', 'update_contact'],
    description: 'Official Intercom Remote MCP for support conversations, contacts, and help articles.',
  },
  {
    rowNumber: 17,
    serverId: 'zendesk',
    displayName: 'Zendesk',
    category: 'Support',
    endpoint: 'https://mcp.zendesk.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['zendesk.com'],
    readOnlyOnly: false,
    readOnlyTools: ['search_tickets', 'get_ticket', 'list_comments', 'search_articles'],
    writeTools: ['create_ticket', 'update_ticket', 'add_comment'],
    description: 'Official Zendesk Remote MCP for support tickets, comments, and knowledge articles.',
  },
  {
    rowNumber: 18,
    serverId: 'airtable',
    displayName: 'Airtable',
    category: 'Data',
    endpoint: 'https://mcp.airtable.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['airtable.com'],
    readOnlyOnly: false,
    readOnlyTools: ['list_bases', 'list_tables', 'list_records', 'get_record', 'search_records'],
    writeTools: ['create_record', 'update_record', 'delete_record'],
    description: 'Official Airtable Remote MCP for bases, tables, and structured records.',
  },
  {
    rowNumber: 19,
    serverId: 'shopify-admin',
    aliases: ['shopify'],
    displayName: 'Shopify Admin',
    category: 'Commerce',
    endpoint: 'https://setup.shopify.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['admin.shopify.com'],
    readOnlyOnly: false,
    readOnlyTools: ['get_products', 'get_orders', 'get_customers', 'get_inventory'],
    writeTools: ['create_product', 'update_product', 'update_inventory', 'fulfill_order'],
    description: 'Official Shopify Admin Remote MCP for store products, orders, customers, and inventory.',
  },
  {
    rowNumber: 20,
    serverId: 'stripe',
    displayName: 'Stripe (Read-Only)',
    category: 'Finance',
    endpoint: 'https://mcp.stripe.com',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['dashboard.stripe.com', 'stripe.com'],
    readOnlyOnly: true,
    readOnlyTools: ['list_customers', 'list_invoices', 'list_payment_intents', 'retrieve_balance', 'search_charges'],
    writeTools: [],
    description: 'Official Stripe Remote MCP (strictly read-only billing, customers, and balances).',
  },
  {
    rowNumber: 21,
    serverId: 'square',
    displayName: 'Square',
    category: 'Finance',
    endpoint: 'https://mcp.squareup.com/sse',
    transport: 'sse',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['squareup.com'],
    readOnlyOnly: false,
    readOnlyTools: ['list_catalog', 'list_orders', 'list_payments', 'list_locations'],
    writeTools: ['create_order', 'update_catalog', 'create_payment'],
    description: 'Official Square Remote MCP for catalog, orders, payments, and locations.',
  },
  {
    rowNumber: 22,
    serverId: 'paypal',
    displayName: 'PayPal',
    category: 'Finance',
    endpoint: 'https://mcp.paypal.com',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['paypal.com'],
    readOnlyOnly: false,
    readOnlyTools: ['list_transactions', 'get_order', 'list_invoices', 'get_dispute'],
    writeTools: ['create_invoice', 'create_order', 'capture_order'],
    description: 'Official PayPal Remote MCP for transactions, orders, invoices, and disputes.',
  },
  {
    rowNumber: 23,
    serverId: 'quickbooks',
    displayName: 'QuickBooks',
    category: 'Finance',
    endpoint: 'https://mcp.quickbooks.intuit.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['quickbooks.intuit.com'],
    readOnlyOnly: false,
    readOnlyTools: ['query_entities', 'get_invoice', 'get_report', 'list_accounts'],
    writeTools: ['create_invoice', 'create_bill', 'update_customer'],
    description: 'Official QuickBooks Remote MCP for accounting entities, invoices, reports, and accounts.',
  },
  {
    rowNumber: 24,
    serverId: 'figma-canva',
    aliases: ['figma', 'canva'],
    subVendors: [
      { serverId: 'figma', endpoint: 'https://mcp.figma.com/mcp', domain: 'figma.com' },
      { serverId: 'canva', endpoint: 'https://mcp.canva.com/mcp', domain: 'canva.com' },
    ],
    displayName: 'Figma / Canva',
    category: 'Design',
    endpoint: 'https://mcp.figma.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['figma.com', 'canva.com'],
    readOnlyOnly: false,
    readOnlyTools: ['get_file', 'get_design', 'list_designs', 'export_node'],
    writeTools: ['create_design', 'post_comment'],
    description: 'Official Figma and Canva Remote MCP for design files, nodes, and exports.',
  },
  {
    rowNumber: 25,
    serverId: 'ops-vendors',
    aliases: ['sentry', 'cloudflare', 'vercel', 'netlify', 'supabase', 'neon'],
    subVendors: [
      { serverId: 'sentry', endpoint: 'https://mcp.sentry.dev/mcp', domain: 'sentry.io' },
      { serverId: 'cloudflare', endpoint: 'https://bindings.mcp.cloudflare.com/mcp', domain: 'dash.cloudflare.com' },
      { serverId: 'vercel', endpoint: 'https://mcp.vercel.com', domain: 'vercel.com' },
      { serverId: 'netlify', endpoint: 'https://netlify-mcp.netlify.app/mcp', domain: 'netlify.com' },
      { serverId: 'supabase', endpoint: 'https://mcp.supabase.com/mcp', domain: 'supabase.com' },
      { serverId: 'neon', endpoint: 'https://mcp.neon.tech/mcp', domain: 'neon.tech' },
    ],
    displayName: 'Ops Vendors (Sentry, Cloudflare, Vercel, Netlify, Supabase, Neon)',
    category: 'Ops',
    endpoint: 'https://mcp.sentry.dev/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE',
    domains: ['sentry.io', 'dash.cloudflare.com', 'vercel.com', 'netlify.com', 'supabase.com', 'neon.tech'],
    readOnlyOnly: false,
    readOnlyTools: ['list_issues', 'get_event', 'list_workers', 'list_deployments', 'query_readonly', 'list_branches'],
    writeTools: ['deploy', 'run_migration', 'delete_project', 'resolve_issue'],
    description: 'Official Ops Remote MCPs across Sentry, Cloudflare, Vercel, Netlify, Supabase, and Neon.',
  },
  {
    rowNumber: 26,
    serverId: 'mapbox',
    displayName: 'Mapbox',
    category: 'Maps',
    endpoint: 'https://mcp.mapbox.com/mcp',
    transport: 'streamable-http',
    authMethod: 'OAuth 2.1 PKCE / Token',
    domains: ['mapbox.com'],
    readOnlyOnly: true,
    readOnlyTools: ['geocode', 'reverse_geocode', 'directions', 'isochrone', 'matrix'],
    writeTools: [],
    description: 'Official Mapbox Remote MCP for geocoding, directions, isochrones, and matrix routing.',
  },
] as const;

const VENDOR_BY_TOKEN = new Map<string, OfficialVendorRemoteMcpEntry>();
const VENDOR_BY_ORIGIN = new Map<string, OfficialVendorRemoteMcpEntry>();
const VENDOR_BY_ENDPOINT = new Map<string, OfficialVendorRemoteMcpEntry>();

function normalizeEndpointUrl(raw: string): string {
  return raw.trim().toLowerCase().replace(/\/+$/, '');
}

for (const row of OFFICIAL_VENDOR_REMOTE_MCPS) {
  VENDOR_BY_TOKEN.set(row.serverId.toLowerCase(), row);
  if (row.aliases) {
    for (const alias of row.aliases) {
      VENDOR_BY_TOKEN.set(alias.toLowerCase(), row);
    }
  }
  const registerUrl = (endpoint: string) => {
    VENDOR_BY_ENDPOINT.set(normalizeEndpointUrl(endpoint), row);
    try {
      const origin = new URL(endpoint).origin.toLowerCase();
      VENDOR_BY_ORIGIN.set(origin, row);
    } catch {
      // ignore invalid static literal
    }
  };
  registerUrl(row.endpoint);
  if (row.subVendors) {
    for (const sv of row.subVendors) {
      VENDOR_BY_TOKEN.set(sv.serverId.toLowerCase(), row);
      registerUrl(sv.endpoint);
    }
  }
}

export function lookupOfficialVendorMcp(slugOrOriginOrAlias: unknown): OfficialVendorRemoteMcpEntry | null {
  if (typeof slugOrOriginOrAlias !== 'string') return null;
  const raw = slugOrOriginOrAlias.trim();
  if (!raw) return null;
  const lower = raw.toLowerCase();

  const byToken = VENDOR_BY_TOKEN.get(lower);
  if (byToken) return byToken;

  const normUrl = normalizeEndpointUrl(lower);
  const byEp = VENDOR_BY_ENDPOINT.get(normUrl);
  if (byEp) return byEp;

  const byOrig = VENDOR_BY_ORIGIN.get(normUrl);
  if (byOrig) return byOrig;

  if (lower.startsWith('https://') || lower.startsWith('http://')) {
    try {
      const parsedOrigin = new URL(raw).origin.toLowerCase();
      return VENDOR_BY_ORIGIN.get(parsedOrigin) ?? null;
    } catch {
      return null;
    }
  }
  return null;
}

const SAFE_MCP_ID_RE = /^[A-Za-z0-9_.-]{1,64}$/;
const SAFE_MCP_SLUG_RE = /^[a-z0-9][a-z0-9_-]{0,47}$/;
const FORBIDDEN_PROTO_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

function parseCatalogAllowedTools(
  raw: unknown,
): { ok: true; allowed: Set<string> } | { ok: false; error: 'invalid_allowed_mcp_tools'; message: string } {
  if (raw === undefined || raw === null) {
    return { ok: true, allowed: new Set() };
  }
  const items: unknown[] | null = raw instanceof Set ? [...raw] : Array.isArray(raw) ? raw : null;
  if (!items) {
    return {
      ok: false,
      error: 'invalid_allowed_mcp_tools',
      message: 'allowedMcpTools must be an array of exact "<slug>/<tool>" strings.',
    };
  }
  if (items.length > 128) {
    return {
      ok: false,
      error: 'invalid_allowed_mcp_tools',
      message: 'allowedMcpTools exceeds maximum of 128 entries.',
    };
  }
  const allowed = new Set<string>();
  for (const item of items) {
    if (typeof item !== 'string') {
      return {
        ok: false,
        error: 'invalid_allowed_mcp_tools',
        message: 'Every allowedMcpTools entry must be a "<slug>/<tool>" string.',
      };
    }
    const trimmed = item.trim();
    if (!trimmed || trimmed.length > 113 || trimmed.includes('*') || trimmed.includes('__')) {
      return {
        ok: false,
        error: 'invalid_allowed_mcp_tools',
        message: `Invalid allowedMcpTools entry "${trimmed}": wildcards and "__" are forbidden; expected exact "<slug>/<tool>".`,
      };
    }
    const parts = trimmed.split('/');
    if (parts.length !== 2) {
      return {
        ok: false,
        error: 'invalid_allowed_mcp_tools',
        message: `Invalid allowedMcpTools entry "${trimmed}": expected exact "<slug>/<tool>" format.`,
      };
    }
    const [slug, tool] = parts as [string, string];
    if (!SAFE_MCP_SLUG_RE.test(slug) || !SAFE_MCP_ID_RE.test(tool) || FORBIDDEN_PROTO_KEYS.has(tool)) {
      return {
        ok: false,
        error: 'invalid_allowed_mcp_tools',
        message: `Invalid allowedMcpTools entry "${trimmed}": "<slug>" and "<tool>" must be safe MCP identifiers without "__".`,
      };
    }
    allowed.add(`${slug}/${tool}`);
  }
  return { ok: true, allowed };
}

export interface VendorMcpToolPolicyInput {
  slug?: string;
  remoteOrigin?: string;
  remoteUrl?: string;
  toolName: string;
  toolMeta?: {
    readOnlyHint?: boolean;
    destructiveHint?: boolean;
  } | null;
  allowedMcpTools?: ReadonlyArray<string> | ReadonlySet<string>;
  writeConsent?: boolean;
}

export interface VendorMcpToolPolicyDecision {
  permitted: boolean;
  status: 200 | 400 | 403;
  error?: 'mcp_tool_not_permitted' | 'invalid_allowed_mcp_tools';
  reason?: string;
  requiresConsent?: boolean;
  readOnlyOnly?: boolean;
  vendor?: OfficialVendorRemoteMcpEntry;
}

function resolveVendorForServer(input: {
  slug?: string;
  remoteOrigin?: string;
  remoteUrl?: string;
}): OfficialVendorRemoteMcpEntry | null {
  const candidates = [
    lookupOfficialVendorMcp(input.slug),
    lookupOfficialVendorMcp(input.remoteUrl),
    lookupOfficialVendorMcp(input.remoteOrigin),
  ].filter((v): v is OfficialVendorRemoteMcpEntry => v !== null);
  if (candidates.length === 0) return null;
  // Security invariant: if any matching identifier/origin is a readOnlyOnly vendor (e.g., Stripe), it takes precedence.
  const readOnlyOnlyMatch = candidates.find((c) => c.readOnlyOnly);
  return readOnlyOnlyMatch ?? candidates[0]!;
}

/**
 * Evaluates whether `toolName` on a catalog (or custom) MCP server is permitted for execution.
 *
 * Security invariants:
 *  - `readOnlyOnly: true` vendors (`stripe`, `mapbox`) block any tool not in `readOnlyTools` or with
 *    `destructiveHint === true` or `readOnlyHint === false` EVEN IF `allowedMcpTools` or `writeConsent: true` is supplied.
 *  - Normal catalog vendors default-permit ONLY when `readOnlyHint === true && destructiveHint !== true` AND
 *    the tool is in `readOnlyTools` (and not in `writeTools`); otherwise explicit exact `<slug>/<tool>` consent is required.
 *  - Custom (non-catalog) servers default-permit `(readOnlyHint === true && destructiveHint !== true)` or exact `<slug>/<tool>` consent.
 */
export function evaluateVendorMcpToolPolicy(input: VendorMcpToolPolicyInput): VendorMcpToolPolicyDecision {
  const toolName = typeof input.toolName === 'string' ? input.toolName.trim() : '';
  if (!toolName || !SAFE_MCP_ID_RE.test(toolName) || toolName.includes('__') || FORBIDDEN_PROTO_KEYS.has(toolName)) {
    return {
      permitted: false,
      status: 403,
      error: 'mcp_tool_not_permitted',
      reason: 'Tool name is missing or not a safe MCP identifier.',
    };
  }

  const parsedAllowed = parseCatalogAllowedTools(input.allowedMcpTools);
  if (!parsedAllowed.ok) {
    return {
      permitted: false,
      status: 400,
      error: 'invalid_allowed_mcp_tools',
      reason: parsedAllowed.message,
    };
  }
  const allowedSet = parsedAllowed.allowed;

  const vendor = resolveVendorForServer(input);
  const cleanSlug =
    typeof input.slug === 'string' && input.slug.trim()
      ? input.slug.trim().toLowerCase()
      : vendor?.serverId ?? '';

  if (vendor && vendor.readOnlyOnly) {
    const metaPermits =
      input.toolMeta === undefined || input.toolMeta === null
        ? true
        : input.toolMeta.readOnlyHint === true && input.toolMeta.destructiveHint !== true;
    const catalogPermits = vendor.readOnlyTools.includes(toolName) && !vendor.writeTools.includes(toolName);
    if (!metaPermits || !catalogPermits) {
      return {
        permitted: false,
        status: 403,
        error: 'mcp_tool_not_permitted',
        readOnlyOnly: true,
        vendor,
        reason: `Vendor "${vendor.serverId}" is strictly read-only; tool "${toolName}" is permanently blocked even with consent.`,
      };
    }
    return {
      permitted: true,
      status: 200,
      readOnlyOnly: true,
      vendor,
    };
  }

  if (vendor) {
    const isCatalogReadOnly = vendor.readOnlyTools.includes(toolName);
    const isCatalogWrite = vendor.writeTools.includes(toolName);
    const metaExplicitReadOnly = input.toolMeta?.readOnlyHint === true && input.toolMeta?.destructiveHint !== true;
    if (isCatalogReadOnly && !isCatalogWrite && metaExplicitReadOnly) {
      return {
        permitted: true,
        status: 200,
        vendor,
      };
    }

    const consentKey = cleanSlug ? `${cleanSlug}/${toolName}` : `${vendor.serverId}/${toolName}`;
    const hasExactConsent = allowedSet.has(consentKey) && input.writeConsent !== false;
    if (hasExactConsent) {
      return {
        permitted: true,
        status: 200,
        requiresConsent: true,
        vendor,
      };
    }

    return {
      permitted: false,
      status: 403,
      error: 'mcp_tool_not_permitted',
      requiresConsent: true,
      vendor,
      reason: `Tool "${cleanSlug || vendor.serverId}/${toolName}" requires readOnlyHint=true, destructiveHint!=true, and catalog read-only status unless explicitly consented via allowedMcpTools as "${cleanSlug || vendor.serverId}/${toolName}".`,
    };
  }

  // Non-catalog custom server
  if (input.toolMeta?.readOnlyHint === true && input.toolMeta?.destructiveHint !== true) {
    return {
      permitted: true,
      status: 200,
    };
  }
  if (cleanSlug && allowedSet.has(`${cleanSlug}/${toolName}`) && input.writeConsent !== false) {
    return {
      permitted: true,
      status: 200,
      requiresConsent: true,
    };
  }

  return {
    permitted: false,
    status: 403,
    error: 'mcp_tool_not_permitted',
    requiresConsent: true,
    reason: `Tool "${cleanSlug ? `${cleanSlug}/` : ''}${toolName}" requires readOnlyHint=true and destructiveHint!=true unless explicitly allow-listed via allowedMcpTools.`,
  };
}

export interface ListableVendorToolShape {
  name: string;
  readOnlyHint?: boolean;
  destructiveHint?: boolean;
  annotations?: {
    readOnlyHint?: boolean;
    destructiveHint?: boolean;
  };
}

/**
 * Filters listed MCP tools for `readOnlyOnly` vendors (such as `stripe` and `mapbox`)
 * so non-read-only or destructive tools are never exposed via `list_tools`.
 */
export function filterVendorListedTools<T extends ListableVendorToolShape>(
  serverRow:
    | { slug?: string; remoteOrigin?: string; remoteUrl?: string }
    | OfficialVendorRemoteMcpEntry
    | null
    | undefined,
  tools: readonly T[],
): T[] {
  if (!Array.isArray(tools) || tools.length === 0) return [];
  if (!serverRow) return [...tools];
  const vendor =
    'readOnlyOnly' in serverRow && 'readOnlyTools' in serverRow
      ? serverRow
      : resolveVendorForServer(serverRow);
  if (!vendor) {
    return [...tools];
  }
  if (vendor.readOnlyOnly) {
    return tools.filter((tool) => {
      if (!tool || typeof tool.name !== 'string') return false;
      const ro = tool.readOnlyHint ?? tool.annotations?.readOnlyHint;
      const des = tool.destructiveHint ?? tool.annotations?.destructiveHint;
      return (
        ro === true &&
        des !== true &&
        vendor.readOnlyTools.includes(tool.name) &&
        !vendor.writeTools.includes(tool.name)
      );
    });
  }
  return tools.map((tool) => {
    if (!tool || typeof tool.name !== 'string') return tool;
    const isCuratedReadOnly = vendor.readOnlyTools.includes(tool.name) && !vendor.writeTools.includes(tool.name);
    if (isCuratedReadOnly) return tool;
    const nextAnnotations = tool.annotations ? { ...tool.annotations, readOnlyHint: false } : undefined;
    return {
      ...tool,
      readOnlyHint: false,
      ...(nextAnnotations ? { annotations: nextAnnotations } : {}),
    };
  });
}

// ============================================================================
// Pure Closed-API Refusal, Internal Dealer Guard & Public Virtual Descriptors
// (Zero runtime imports; re-exported by `hub/src/mcp-virtual.ts`)
// ============================================================================

export type ClosedApiMcpTarget = 'linkedin' | 'indeed' | 'glassdoor' | 'zillow';

export interface McpTargetMatchInput {
  slug?: unknown;
  name?: unknown;
  remoteUrl?: unknown;
  remoteOrigin?: unknown;
  query?: unknown;
}

export type ClosedApiMcpClassification =
  | {
      refused: true;
      status: 403;
      error: 'closed_api_refusal';
      target: ClosedApiMcpTarget;
      guidance: string;
    }
  | {
      refused: false;
    };

export const CLOSED_API_MCP_TARGETS: ReadonlyArray<{
  id: ClosedApiMcpTarget;
  domains: readonly string[];
  officialApi: string;
}> = [
  { id: 'linkedin', domains: ['linkedin.com', 'licdn.com', 'lnkd.in'], officialApi: 'LinkedIn Official API' },
  { id: 'indeed', domains: ['indeed.com'], officialApi: 'Indeed Official API' },
  { id: 'glassdoor', domains: ['glassdoor.com'], officialApi: 'Glassdoor Official API' },
  { id: 'zillow', domains: ['zillow.com', 'zillowgroup.com'], officialApi: 'Zillow Official API' },
];

function tokenizeMcpText(raw: string): string[] {
  return raw
    .trim()
    .toLowerCase()
    .split(/[^a-z0-9]+/)
    .filter(Boolean);
}

function extractHostnameSafe(rawUrl: string): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) return '';
  try {
    return new URL(trimmed).hostname.toLowerCase().replace(/\.+$/, '');
  } catch {
    return '';
  }
}

function hostMatchesDomain(hostname: string, domain: string): boolean {
  return hostname === domain || hostname.endsWith(`.${domain}`);
}

export function classifyClosedApiMcpTarget(input: McpTargetMatchInput): ClosedApiMcpClassification {
  const strings = [input.slug, input.name, input.remoteUrl, input.remoteOrigin, input.query]
    .filter((v): v is string => typeof v === 'string' && v.trim().length > 0)
    .map((v) => v.trim());

  for (const val of strings) {
    const lower = val.toLowerCase();
    const host = extractHostnameSafe(val);
    const tokens = tokenizeMcpText(val);

    for (const target of CLOSED_API_MCP_TARGETS) {
      if (host && target.domains.some((d) => hostMatchesDomain(host, d))) {
        return {
          refused: true,
          status: 403,
          error: 'closed_api_refusal',
          target: target.id,
          guidance: `${target.id} enforces a closed-API and anti-scraping policy; Virtual OAuth MCP and crawler cookie scraping are refused. Use the official API or user-authorized MCP (${target.officialApi}).`,
        };
      }
      if (
        lower === target.id ||
        tokens.includes(target.id) ||
        target.domains.some((d) => lower.includes(d))
      ) {
        return {
          refused: true,
          status: 403,
          error: 'closed_api_refusal',
          target: target.id,
          guidance: `${target.id} enforces a closed-API and anti-scraping policy; Virtual OAuth MCP and crawler cookie scraping are refused. Use the official API or user-authorized MCP (${target.officialApi}).`,
        };
      }
    }
  }
  return { refused: false };
}

const INTERNAL_DEALER_PORTAL_SLUGS = new Set(['dealer-portal-internal', 'dealer_portal_internal', 'qbp', 'jbi', 'hlc']);
const INTERNAL_DEALER_PORTAL_DOMAINS = ['qbp.com', 'jbi.bike', 'hlc.bike'] as const;

export function isInternalOnlyDealerPortalTarget(input: McpTargetMatchInput): boolean {
  const strings = [input.slug, input.name, input.remoteUrl, input.remoteOrigin, input.query]
    .filter((v): v is string => typeof v === 'string' && v.trim().length > 0)
    .map((v) => v.trim());

  for (const val of strings) {
    const lower = val.toLowerCase();
    if (INTERNAL_DEALER_PORTAL_SLUGS.has(lower) || lower.includes('dealer-portal-internal')) {
      return true;
    }
    const host = extractHostnameSafe(val);
    if (host && INTERNAL_DEALER_PORTAL_DOMAINS.some((d) => hostMatchesDomain(host, d))) {
      return true;
    }
    if (INTERNAL_DEALER_PORTAL_DOMAINS.some((d) => lower.includes(d))) {
      return true;
    }
    const tokens = tokenizeMcpText(val);
    if (tokens.some((t) => INTERNAL_DEALER_PORTAL_SLUGS.has(t))) {
      return true;
    }
  }
  return false;
}

export interface PublicVirtualOAuthMcpDescriptor {
  serverId: 'strava' | 'trailforks' | 'garmin-connect';
  displayName: string;
  category: string;
  mcpEndpoint: string;
  apiBaseUrl: string;
  domains: readonly string[];
  description: string;
  readOnlyTools: readonly string[];
  writeTools: readonly string[];
}

export const PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS: readonly PublicVirtualOAuthMcpDescriptor[] = [
  {
    serverId: 'strava',
    displayName: 'Strava',
    category: 'Sports & Fitness',
    mcpEndpoint: 'https://www.strava.com/mcp',
    apiBaseUrl: 'https://www.strava.com/api/v3',
    domains: ['strava.com', 'www.strava.com'],
    description: 'Virtual OAuth MCP facade for Strava athlete profiles, activities, routes, and segments.',
    readOnlyTools: ['get_athlete', 'list_activities', 'get_activity', 'list_routes', 'get_segment', 'explore_segments'],
    writeTools: ['create_activity', 'update_activity'],
  },
  {
    serverId: 'trailforks',
    displayName: 'Trailforks',
    category: 'Outdoor & Trails',
    mcpEndpoint: 'https://www.trailforks.com/mcp',
    apiBaseUrl: 'https://www.trailforks.com/api/1',
    domains: ['trailforks.com', 'www.trailforks.com'],
    description: 'Virtual OAuth MCP facade for Trailforks trail conditions, routes, and ride reports.',
    readOnlyTools: ['get_trail', 'search_trails', 'get_trail_reports', 'list_routes'],
    writeTools: ['submit_trail_report'],
  },
  {
    serverId: 'garmin-connect',
    displayName: 'Garmin Connect',
    category: 'Sports & Fitness',
    mcpEndpoint: 'https://apis.garmin.com/mcp',
    apiBaseUrl: 'https://apis.garmin.com/wellness-api/rest',
    domains: ['connect.garmin.com', 'apis.garmin.com'],
    description: 'Virtual OAuth MCP facade for Garmin Connect activities, wellness summaries, and routes.',
    readOnlyTools: ['list_activities', 'get_wellness_summary', 'get_route'],
    writeTools: ['upload_course'],
  },
] as const;

export function toOfficialVendorCatalogDiscoveryEntry(
  row: OfficialVendorRemoteMcpEntry,
): OfficialVendorDiscoveryEntry {
  return {
    id: row.serverId,
    serverId: row.serverId,
    slug: row.serverId,
    name: row.serverId,
    title: row.displayName,
    description: row.description,
    category: row.category,
    ...(row.aliases && row.aliases.length > 0 ? { aliases: [...row.aliases] } : {}),
    sources: ['official-registry'],
    trustTier: 'official',
    untrusted: false,
    readOnlyOnly: row.readOnlyOnly,
    hasRemote: true,
    remotes: [
      {
        type: row.transport,
        url: row.endpoint,
        headers: [],
      },
    ],
    packages: [],
    domains: [...row.domains],
  };
}

export function listPublicVirtualMcpCatalogEntries(): OfficialVendorDiscoveryEntry[] {
  return PUBLIC_VIRTUAL_OAUTH_MCP_DESCRIPTORS.map((v) => ({
    id: v.serverId,
    serverId: v.serverId,
    slug: v.serverId,
    name: v.serverId,
    title: v.displayName,
    description: v.description,
    category: v.category,
    sources: ['official-registry'],
    trustTier: 'official',
    untrusted: false,
    readOnlyOnly: false,
    hasRemote: true,
    remotes: [
      {
        type: 'streamable-http',
        url: v.mcpEndpoint,
        headers: [],
      },
    ],
    packages: [],
    domains: [...v.domains],
  }));
}

export function buildCatalogToolSchemaList(
  readOnlyTools: readonly string[],
  writeTools: readonly string[],
): CachedMcpToolSchema[] {
  const out: CachedMcpToolSchema[] = [];
  for (const name of readOnlyTools) {
    out.push({
      name,
      title: name.replace(/[_-]+/g, ' '),
      description: `Read-only tool ${name}`,
      readOnlyHint: true,
      destructiveHint: false,
      inputSchema: { type: 'object', properties: { query: { type: 'string' }, id: { type: 'string' }, url: { type: 'string' } } },
    });
  }
  for (const name of writeTools) {
    out.push({
      name,
      title: name.replace(/[_-]+/g, ' '),
      description: `Mutating tool ${name} (requires explicit per-call consent)`,
      readOnlyHint: false,
      destructiveHint: /^(?:delete|remove|destroy|submit|upload)_/i.test(name),
      inputSchema: { type: 'object', properties: {} },
    });
  }
  return out;
}
