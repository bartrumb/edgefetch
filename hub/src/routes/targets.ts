/** Where a fetch may be sent; the hub itself is not a target. */
import type { FetchTarget } from '../agent-hub';

export const ALLOWED_TARGETS: FetchTarget[] = ['auto', 'agent'];
