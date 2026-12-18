// Test support: not part of the Worker.
import { VALID_CATALOG_PLATFORMS } from '../../../src/extractors/commerce-engine';
import { type DeclarativeAdapterManifest, buildAdapterFromValidatedManifest } from '../../../src/extractors/declarative.ts';
import { type SiteAdapter } from '../../../src/extractors/types';
import { callCoreWasm } from '../../../src/wasm-bridge';

export function matchesApprovedWildcard(rawWildcard: string, rawCandidate: string): boolean {
  return callCoreWasm<{ ok: boolean }>('matches_approved_wildcard', {
    wildcard: String(rawWildcard ?? ''),
    candidate: String(rawCandidate ?? ''),
  }).ok;
}

export function validateDeclarativeManifestObject(m: DeclarativeAdapterManifest): DeclarativeAdapterManifest {
  if (!m || typeof m !== 'object' || Array.isArray(m)) {
    throw new Error('Declarative manifest root must be an object');
  }
  if (m.catalog !== undefined) {
    if (!m.catalog || typeof m.catalog !== 'object' || Array.isArray(m.catalog)) {
      throw new Error(`[${String(m.id ?? 'unknown')}] catalog must be a valid object`);
    }
    if (typeof m.catalog.platform !== 'string' || !VALID_CATALOG_PLATFORMS.has(m.catalog.platform)) {
      throw new Error(
        `[${String(m.id ?? 'unknown')}] unsupported catalog.platform "${String((m.catalog as { platform?: unknown }).platform)}" (expected "shopify" or "woocommerce")`,
      );
    }
  }
  const res = callCoreWasm<{ ok: boolean; error?: string; manifest?: DeclarativeAdapterManifest }>('validate_manifest', {
    raw: JSON.stringify(m),
    isJson: true,
  });
  if (!res.ok || !res.manifest) {
    throw new Error(res.error || 'Invalid declarative manifest');
  }
  return res.manifest;
}

export function parseDeclarativeManifest(input: DeclarativeAdapterManifest | string): DeclarativeAdapterManifest {
  if (typeof input !== 'string') {
    return validateDeclarativeManifestObject(input);
  }
  const res = callCoreWasm<{ ok: boolean; error?: string; manifest?: DeclarativeAdapterManifest }>('validate_manifest', {
    raw: input,
    isJson: false,
  });
  if (!res.ok || !res.manifest) {
    throw new Error(res.error || 'Invalid declarative YAML manifest');
  }
  return res.manifest;
}

export function compileDeclarativeAdapter(manifestOrYaml: DeclarativeAdapterManifest | string): SiteAdapter {
  const manifest = parseDeclarativeManifest(manifestOrYaml);
  return buildAdapterFromValidatedManifest(manifest, false);
}

export function compileValidatedManifestSet(manifests: readonly DeclarativeAdapterManifest[]): SiteAdapter[] {
  const validatedList: DeclarativeAdapterManifest[] = [];
  for (const raw of manifests) {
    validatedList.push(validateDeclarativeManifestObject(raw));
  }
  const setRes = callCoreWasm<{ ok: boolean; error?: string }>('validate_manifest_set', {
    claimsOnly: true,
    manifests: validatedList.map(({ id, name, category, description, domains, catalog, match, twin, routes }) => ({
      id,
      name,
      category,
      description,
      domains,
      ...(catalog ? { catalog } : {}),
      ...(match ? { match } : {}),
      ...(twin ? { twin } : {}),
      ...(routes ? { routes: routes.map((r) => ({ match: r.match, twin: r.twin })) } : {}),
    })),
  });
  if (!setRes.ok) {
    throw new Error(setRes.error || 'Manifest set validation failed');
  }
  return validatedList.map((m) => buildAdapterFromValidatedManifest(m, true));
}
