#!/usr/bin/env bash
# Runs after the operator image has been pushed under its development tag.
set -euo pipefail
for tool in helm yq gcloud jq python3; do
  command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
done
dist="$RUNNER_TEMP/release-stage"
mkdir -p "$dist"
chart=deploy/operator
if [[ "$MODE" == image ]]; then
  helm pull "oci://$CHART_REPOSITORY/operator" --version "$BASELINE" --untar --untardir "$dist"
  chart="$dist/operator"
else
  helm package "$chart" --destination "$dist"
  mv "$dist/operator-$FINAL_CHART.tgz" "$dist/final.tgz"
fi
test_chart="2.0.0-dev.test.$GITHUB_RUN_ID.$GITHUB_RUN_ATTEMPT"
yq -i '.["wandb-operator"].image.tag = strenv(IMAGE_TAG)' "$chart/values.yaml"
helm package "$chart" --version "$test_chart" --app-version "$IMAGE_TAG" --destination "$dist"
helm template check "$dist/operator-$test_chart.tgz" > "$dist/test.yaml"
for component in operator crd-installer; do
  images=$(COMPONENT="$component" yq ea -r \
    'select(.kind == "Deployment" or .kind == "Job") | .spec.template.spec.containers[] | select(.name == strenv(COMPONENT)) | .image' \
    "$dist/test.yaml" | sort -u)
  grep -Fxq "$IMAGE_REPOSITORY:$IMAGE_TAG" <<< "$images" || { echo "Wrong $component image" >&2; exit 1; }
done
if [[ "$MODE" == both ]]; then
  helm template check "$dist/final.tgz" > "$dist/final.yaml"
  python3 - "$dist" "$test_chart" <<'PY'
import os, sys
from pathlib import Path
dist = Path(sys.argv[1])
expected = (dist / "test.yaml").read_text().replace(sys.argv[2], os.environ["FINAL_CHART"])
expected = expected.replace(os.environ["IMAGE_TAG"], os.environ["IMAGE_VERSION"])
if (dist / "final.yaml").read_text() != expected:
    sys.exit("Customer chart renders different resources from the candidate")
PY
fi
helm push "$dist/operator-$test_chart.tgz" "oci://$CHART_REPOSITORY"
digest() {
  gcloud artifacts docker images describe "$1" --format='value(image_summary.digest)'
}
image_digest=$(digest "$IMAGE_REPOSITORY:$IMAGE_TAG")
test_digest=$(digest "$CHART_REPOSITORY/operator:$test_chart")
[[ "$image_digest" =~ ^sha256:[a-f0-9]{64}$ && "$test_digest" =~ ^sha256:[a-f0-9]{64}$ ]]
package_digest=""
if [[ "$MODE" == both ]]; then
  package_digest="sha256:$(sha256sum "$dist/final.tgz" | cut -d' ' -f1)"
fi
jq -n --arg sha "$(git rev-parse HEAD)" --arg test_chart "$test_chart" --arg test_image "$IMAGE_TAG" \
  --arg image_digest "$image_digest" --arg test_chart_digest "$test_digest" \
  --arg package_digest "$package_digest" --argjson stage_attempt "$GITHUB_RUN_ATTEMPT" \
  '{sha:$sha,test_chart:$test_chart,test_image:$test_image,image_digest:$image_digest,
    test_chart_digest:$test_chart_digest,package_digest:$package_digest,stage_attempt:$stage_attempt}' > "$dist/stage.json"
echo "test_chart=$test_chart" >> "$GITHUB_OUTPUT"
