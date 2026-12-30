#!/usr/bin/env bash
set -euo pipefail

destination=${1%/}
logs_version=$2
logs_sha=$3
metrics_version=$4
metrics_sha=$5
traces_version=$6
traces_sha=$7

for tool in curl tar unzip jq; do
    command -v "$tool" >/dev/null || { echo "$tool is required to prepare Grafana plugins" >&2; exit 1; }
done
if command -v sha256sum >/dev/null; then
    sha=(sha256sum)
elif command -v shasum >/dev/null; then
    sha=(shasum -a 256)
else
    echo "sha256sum or shasum is required to verify Grafana plugins" >&2
    exit 1
fi

mkdir -p "$(dirname "$destination")"
work=$(mktemp -d "$destination.tmp.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
mkdir "$work/plugins"

download_plugin() {
    local id=$1 version=$2 checksum=$3 url=$4
    local archive="$work/$id.archive"
    echo "Fetching $id $version"
    curl --fail --silent --show-error --location --retry 3 --output "$archive" "$url"
    (cd "$work" && printf '%s  %s.archive\n' "$checksum" "$id" | "${sha[@]}" -c -)
    if [[ $url == *.tar.gz ]]; then
        tar -xzf "$archive" -C "$work/plugins"
    else
        unzip -q "$archive" -d "$work/plugins"
    fi
    local plugin="$work/plugins/$id"
    jq -e --arg id "$id" --arg version "$version" \
        '.id == $id and .info.version == $version' "$plugin/plugin.json" >/dev/null
    test -s "$plugin/MANIFEST.txt" || { echo "Missing $id signature manifest" >&2; exit 1; }
}

logs_id=victoriametrics-logs-datasource
catalog=https://grafana.com/api/plugins
download_plugin "$logs_id" "$logs_version" "$logs_sha" \
    "https://github.com/VictoriaMetrics/victorialogs-datasource/releases/download/v$logs_version/$logs_id-v$logs_version.tar.gz"
download_plugin grafana-metricsdrilldown-app "$metrics_version" "$metrics_sha" \
    "$catalog/grafana-metricsdrilldown-app/versions/$metrics_version/download"
download_plugin grafana-exploretraces-app "$traces_version" "$traces_sha" \
    "$catalog/grafana-exploretraces-app/versions/$traces_version/download"

# Serialize only publication so concurrent builds cannot nest one bundle inside another.
mkdir "$destination.lock" || { echo "Cannot acquire $destination.lock" >&2; exit 1; }
cleanup() {
    if [[ -d "$work/previous" && ! -e "$destination" ]]; then
        mv "$work/previous" "$destination"
    fi
    rmdir "$destination.lock"
    rm -rf "$work"
}
trap cleanup EXIT
if [[ -e "$destination" ]]; then
    mv "$destination" "$work/previous"
fi
mv "$work/plugins" "$destination"
