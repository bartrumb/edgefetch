// Test support: not part of the Worker.
import { DEFAULT_EDGEFETCH_UA } from '../../src/adapter-policy.ts';

export const USER_AGENT_PROFILES: Readonly<Record<string, string>> = {
  default: DEFAULT_EDGEFETCH_UA,
  'weather-gov': 'EdgeFetch/2.7 (bot@edgefetch.dev; weather-gov-client)',
  openstreetmap: 'EdgeFetch/2.7 (bot@edgefetch.dev; osm-polite-client)',
  'sec-edgar': 'EdgeFetch/2.7 (bot@edgefetch.dev; sec-edgar-client)',
  usajobs: 'EdgeFetch/2.7 (bot@edgefetch.dev; usajobs-client)',
  musicbrainz: 'EdgeFetch/2.7 (bot@edgefetch.dev; musicbrainz-client)',
};
