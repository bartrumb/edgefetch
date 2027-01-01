#!/usr/bin/env bash
# Checks the staged changes of an adapter auto-heal patch before they are committed or uploaded.
#
# The patch is written by the job that reads live pages and model output, so it is checked here file by file:
#   - added or changed files must be adapter manifests, adapter fixtures, adapter READMEs, adapter goldens, or the
#     adapter status files, and must be plain files (no symlinks, submodules or executables);
#   - deleted files must lie under the adapter or golden directories (a quarantined adapter is deleted whole).
# Renames are read as a deletion plus an addition, so the old path of a moved file is checked too.
#
# The job that applies a downloaded patch must copy this script out of the work tree before applying it.
set -euo pipefail

bad=""
note() {
  bad="${bad}${bad:+$'\n'}$1"
}

# The list is written to a file first: a failing git command must stop the check, not leave it with nothing to read.
staged="$(mktemp)"
trap 'rm -f "$staged"' EXIT
git diff --cached --no-renames --raw -z >"$staged"

while IFS= read -r -d '' meta && IFS= read -r -d '' path; do
  read -r _ new_mode _ _ status <<<"${meta#:}"
  case "$status" in
    A | M)
      if [ "$new_mode" != "100644" ]; then
        note "$path (file mode $new_mode)"
        continue
      fi
      case "$path" in
        internal/extract/adapters/*/adapter.yaml | internal/extract/adapters/*/fixtures/*.json | internal/extract/adapters/*/README.md) ;;
        internal/extract/testdata/adapter_goldens/*.json) ;;
        docs/adapters/live-status.json | docs/adapters/removed-adapters.json | README.md) ;;
        *) note "$path (added or changed)" ;;
      esac
      ;;
    D)
      case "$path" in
        internal/extract/adapters/* | internal/extract/testdata/adapter_goldens/*) ;;
        *) note "$path (deleted)" ;;
      esac
      ;;
    *)
      note "$path (change type $status)"
      ;;
  esac
done <"$staged"

if [ -n "$bad" ]; then
  echo "::error::Adapter auto-heal patch touches paths outside the strict allowlist:"
  printf '%s\n' "$bad"
  exit 1
fi
