/** The names in `HUB_SHARDS`, a comma-separated list. Each is a Durable Object that nodes connect to; the first one also keeps the hub's settings. */
export function hubShardNames(setting: string | undefined): [string, ...string[]] {
  const [first = 'global', ...rest] = (setting ?? '')
    .split(',')
    .map((s) => s.trim())
    .filter((s) => /^[a-z0-9_-]{1,32}$/i.test(s));
  return [first, ...rest];
}
