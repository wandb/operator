#!/usr/bin/env bash
set -euo pipefail

for tool in helm tar patch mktemp mv rm; do
    if ! command -v "$tool" >/dev/null; then
        echo "Required tool not found: $tool" >&2
        exit 1
    fi
done

case "${1:-}" in
    build|update) ;;
    *)
        echo "Usage: $0 {build|update} [Helm dependency flags]" >&2
        exit 1
        ;;
esac

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
chart="$root/deploy/operator"
helm dependency "$@" "$chart"

set -- "$chart"/charts/moco-*.tgz
if [[ $# -ne 1 || ! -f "$1" ]]; then
    echo "Expected exactly one MOCO chart archive in $chart/charts" >&2
    exit 1
fi
archive="$1"

# Package the overlay into the chart so Helm and WSM installs need no post-renderer.
workdir="$(mktemp -d "$chart/charts/.moco-overlay.XXXXXX")"
trap 'rm -rf "$workdir"' EXIT
tar -xzf "$archive" -C "$workdir"
patch -d "$workdir" -p0 -F 0 --forward --batch < "$root/deploy/patches/moco-controller-security.patch"
helm package "$workdir/moco" --destination "$workdir"
mv "$workdir/${archive##*/}" "$archive"
