/**
 * Per-isolate memo of the embedded adapter bundle's hub registry view (Go `extract.BuiltinManifestRegistryViewJSON`,
 * WASM op `manifest_registry_view`).
 *
 * The Worker no longer bundles `compiled.json`: the same bundle is already embedded in `edgefetch-core.wasm`, and the
 * few fields the hub reads (adapter metadata and routing hints for `extractors/declarative.ts`, the keyless adapter
 * count for `openapi.ts`, and the adapter ids `dev-telemetry.ts` may emit) are served from Go on first use, then kept
 * for the life of the isolate. Nothing here runs at module load, so routes that never touch adapters (health, OAuth,
 * favicon, CORS preflight) never start the Go engine for it.
 *
 * The view is a projection, not full manifests: twin/route/extract bodies stay in Go (built-in adapters always
 * resolve and extract through WASM by `adapterId`), and bodies the hub only tests for presence come back as `{}`.
 */
import type { CompiledManifestBundle } from './extractors/declarative';
import { callCoreWasm } from './wasm-bridge';

let registryView: CompiledManifestBundle | null = null;

/** Returns the embedded baseline bundle's registry view, asking the Go engine once per isolate. */
export function getBuiltinManifestRegistryView(): CompiledManifestBundle {
  if (!registryView) {
    const view = callCoreWasm<CompiledManifestBundle>('manifest_registry_view', {});
    if (!view || !Array.isArray(view.manifests)) {
      throw new Error('manifest_registry_view: malformed response from the Go engine');
    }
    registryView = view;
  }
  return registryView;
}

/**
 * Wraps `derive` so it runs on first use and again only if the view memo was reset (tests), never at module load.
 */
export function memoizeOnManifestView<T>(derive: (view: CompiledManifestBundle) => T): () => T {
  let source: CompiledManifestBundle | null = null;
  let value: T;
  return () => {
    const view = getBuiltinManifestRegistryView();
    if (view !== source) {
      value = derive(view);
      source = view;
    }
    return value;
  };
}

/** Test seam: forget the memo, as in a fresh isolate. */
export function resetBuiltinManifestRegistryViewForTests(): void {
  registryView = null;
}
