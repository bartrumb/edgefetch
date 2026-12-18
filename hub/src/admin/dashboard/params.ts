import type { FetchTarget } from '../../agent-hub';
import type { AdminPrincipal } from '../../oauth';

export interface DashboardParams {
  serviceName: string;
  mcpSlug: string;
  sampleUrl: string;
  origin: string;
  csrf: string;
  principal?: Pick<AdminPrincipal, 'userId' | 'role' | 'githubLogin'>;
  allowedTargets: FetchTarget[];
  defaultTarget: FetchTarget;
}
