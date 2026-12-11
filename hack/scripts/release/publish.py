"""Check release destinations and publish the artifacts that passed WESTest."""

import json
from pathlib import Path
from urllib.request import Request, urlopen

from common import CHART, IMAGE, REPO, api, check_chart, command, customer_tags, digest, manifest_digest
from versions import VERSION, check_version, order


def create_tag(tag, sha):
    annotated = api("git/tags", method="POST", body={"tag": tag, "message": f"Release {tag}",
                    "object": sha, "type": "commit"})
    api("git/refs", method="POST", body={"ref": "refs/tags/" + tag, "sha": annotated["sha"]})


def chart_package_matches(chart, manifest, package):
    host, path = CHART.split("/", 1)
    req = Request(f"https://{host}/v2/{path}/manifests/{manifest}",
                  headers={"Accept": "application/vnd.oci.image.manifest.v1+json"})
    with urlopen(req, timeout=60) as response:
        raw = response.read()
    layers = json.loads(raw)["layers"]
    if (digest(raw) != manifest or not any(layer["mediaType"] == "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
                                           and layer["digest"] == package for layer in layers)):
        raise ValueError(f"Chart {chart} does not contain the verified Helm package")


def release_notes(candidate):
    r, s = candidate["request"], candidate["stage"]
    lines = [f"Operator `{r['image']}` (`{s['image_digest']}`).",
             f"Tested commit `{s['sha']}`. [Nightly WESTest](https://github.com/{REPO}/actions/runs/{candidate['test_run']})."]
    if r["chart"]:
        lines += [f"Chart `{r['chart']}` installs this image. Upgrade from chart `{r['baseline']}` was tested."]
    else:
        lines += [f"Tested with chart `{r['baseline']}`. Use your existing release name, namespace and values file:",
                  f"```sh\nhelm upgrade RELEASE oci://{CHART} --namespace NAMESPACE --version {r['baseline']} "
                  f"-f values.yaml --set-string wandb-operator.image.tag={r['image']}\n```",
                  "On a later chart upgrade, remove the image override and apply your own values file. "
                  "Using --reuse-values can retain the old pin. Keep the image at or above the chart default "
                  "because the installer applies the CRDs embedded in that image."]
    return "\n\n".join(lines)


def publish(candidate):
    request, stage = candidate["request"], candidate["stage"]
    version, chart = request["image"], request["chart"]
    image_tag, chart_tag = "v" + version, "operator-" + chart
    for repo, tag in [(IMAGE, version), (CHART, chart)]:
        if tag and manifest_digest(repo, tag) is not None:
            raise ValueError(f"{repo}:{tag} already exists. Choose a new version.")
    tags = [image_tag, chart_tag] if chart else [image_tag]
    for tag in tags:
        if api("git/ref/tags/" + tag, optional=True) is not None:
            raise ValueError(f"Git tag {tag} already exists. Choose a new version.")
    if api("releases/tags/" + image_tag, optional=True) is not None:
        raise ValueError(f"GitHub Release {image_tag} already exists. Choose a new version.")
    published_images = customer_tags(IMAGE)
    check_version(published_images, version)
    check_chart(request["baseline"], chart, version)
    if chart and digest(Path("final.tgz").read_bytes()) != stage["package_digest"]:
        raise ValueError("Customer package changed")

    for tag in tags:
        create_tag(tag, stage["sha"])
    wanted = stage["image_digest"]
    command("gcloud", "artifacts", "docker", "tags", "add", "--quiet", IMAGE + "@" + wanted, IMAGE + ":" + version)
    if manifest_digest(IMAGE, version) != wanted:
        raise ValueError("Promoted image does not match WESTest digest")
    body = release_notes(candidate)
    if chart:
        command("helm", "push", "final.tgz", "oci://" + CHART.rsplit("/", 1)[0])
        manifest = manifest_digest(CHART, chart)
        chart_package_matches(chart, manifest, stage["package_digest"])
        body += f"\n\nChart registry digest: `{manifest}`."
    release_args = []
    if order(version)[2] != 2 or (chart and order(chart)[2] != 2):
        release_args.append("--prerelease")
    elif any(VERSION.fullmatch(v) and order(v)[2] == 2 and order(v) > order(version)
             for v in published_images):
        release_args.append("--latest=false")
    command("gh", "release", "create", image_tag, "--repo", REPO, "--target", stage["sha"],
            "--verify-tag", "--generate-notes", "--title", image_tag, "--notes", body, *release_args)


if __name__ == "__main__":
    publish(json.loads(Path("authorized.json").read_text()))
