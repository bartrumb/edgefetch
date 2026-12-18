// Test support: not part of the Worker.
import { type ArtifactRetention } from '../../src/storage.ts';

/**
 * Whether a finished fetch goes to the ingest pipeline. `off` is the caller saying this response is throwaway, so it
 * writes no manifest and starts no Workflow.
 */
export function shouldIngestFetchReply(params: {
  status: number;
  retention: ArtifactRetention | 'off' | undefined;
  hasArtifacts: boolean;
  hasMeta: boolean;
}): boolean {
  return params.status === 200 && params.hasArtifacts && params.hasMeta && params.retention !== 'off';
}
