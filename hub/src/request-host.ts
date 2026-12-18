/** The host a URL names, in lower case and without a trailing dot. */
export function extractPrimaryHost(rawUrl: unknown): string | null {
  if (typeof rawUrl !== 'string' || !rawUrl) return null;
  try {
    return new URL(rawUrl).hostname.toLowerCase().replace(/\.+$/, '') || null;
  } catch {
    return null;
  }
}

/** The hosts a fetch call asks for, in alphabetical order. */
export function extractDistinctHostsFromBody(rawBody: string): string[] {
  try {
    const { requests } = JSON.parse(rawBody) as { requests?: Array<{ url?: unknown }> };
    if (!Array.isArray(requests)) return [];
    return [...new Set(requests.map((r) => extractPrimaryHost(r?.url)).filter((h) => h !== null))].sort();
  } catch {
    return [];
  }
}
