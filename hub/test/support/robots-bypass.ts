// Test support: not part of the Worker.

export interface RobotsBypassTraceStep {
  step: 'robots_bypass';
  outcome: 'robots_bypassed';
  host: string;
  source: 'robots_bypass_hosts';
  hop: number;
}
