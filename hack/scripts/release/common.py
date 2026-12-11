"""Small adapters for release workflows running in a checked-out GitHub repository."""

import hashlib
import io
import json
import os
import re
import subprocess
import zipfile
from urllib.error import HTTPError
from urllib.parse import quote, urljoin
from urllib.request import Request, urlopen

from versions import chart_neighbors, check_default, check_version, order

REPO = os.environ.get("GITHUB_REPOSITORY", "wandb/operator")
IMAGE = "us-docker.pkg.dev/wandb-production/public/wandb/operator"
CHART = "us-docker.pkg.dev/wandb-production/public/wandb/charts/operator"


def command(*args):
    return subprocess.check_output(args, text=True).strip()


def output(key, value):
    value = str(value)
    if "\n" in value or "\r" in value:
        raise ValueError(f"Multiline output: {key}")
    with open(os.environ["GITHUB_OUTPUT"], "a") as file:
        print(f"{key}={value}", file=file)


def number(value):
    if not re.fullmatch(r"[1-9][0-9]*", str(value)):
        raise ValueError("Expected positive numeric GitHub ID")
    return int(value)


def digest(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def api(path, *, method="GET", body=None, optional=False):
    result = subprocess.run(["gh", "api", "-H", "X-GitHub-Api-Version: 2026-03-10",
                             "--method", method, f"repos/{REPO}/{path}"]
                            + (["--input", "-"] if body is not None else []),
                            input=json.dumps(body) if body is not None else None,
                            text=True, capture_output=True)
    if result.returncode:
        if optional and "(HTTP 404)" in result.stderr:
            return None
        raise RuntimeError(result.stderr.strip())
    return json.loads(result.stdout) if result.stdout.strip() else None


def pages(path):
    data = command("gh", "api", "--paginate", "--slurp", f"repos/{REPO}/{path}")
    return json.loads(data)


def artifact(run_id, name):
    rows = api(f"actions/runs/{number(run_id)}/artifacts?name={quote(name)}")
    if rows["total_count"] != 1 or rows["artifacts"][0]["expired"]:
        raise ValueError(f"Missing, expired or ambiguous artifact {name}")
    item = rows["artifacts"][0]
    raw = subprocess.check_output(["gh", "api", f"repos/{REPO}/actions/artifacts/{item['id']}/zip"])
    if digest(raw) != item["digest"]:
        raise ValueError(f"Artifact digest mismatch for {name}")
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        return {info.filename: archive.read(info) for info in archive.infolist()}


def verified_run(run_id, workflow, event, *, branch="main"):
    run = api(f"actions/runs/{number(run_id)}")
    events = (event,) if isinstance(event, str) else event
    if (run["path"] != ".github/workflows/" + workflow or run["event"] not in events
            or run["head_branch"] != branch or run["repository"]["full_name"] != REPO
            or run["head_repository"]["full_name"] != REPO or run["conclusion"] != "success"):
        raise ValueError(f"Unverified run {run_id} for {workflow}")
    return run


def registry_tags(repository):
    host, path = repository.split("/", 1)
    endpoint = f"https://{host}/v2/{path}/tags/list"
    url = endpoint + "?n=1000"
    tags = []
    seen = set()
    while url:
        if url.split("?")[0] != endpoint or url in seen:
            raise ValueError("Invalid tag pagination link")
        seen.add(url)
        with urlopen(url, timeout=60) as response:
            tags.extend(json.load(response)["tags"] or [])
            link = response.headers.get("Link", "")
        match = re.fullmatch(r'<([^>]+)>;\s*rel="next"', link)
        if link and not match:
            raise ValueError("Invalid registry Link header")
        url = urljoin(url, match[1]) if match else ""
    return tags


def manifest_digest(repository, version):
    host, path = repository.split("/", 1)
    headers = {"Accept": ", ".join(["application/vnd.oci.image.manifest.v1+json",
               "application/vnd.oci.image.index.v1+json",
               "application/vnd.docker.distribution.manifest.v2+json",
               "application/vnd.docker.distribution.manifest.list.v2+json"])}
    req = Request(f"https://{host}/v2/{path}/manifests/{quote(version)}", headers=headers)
    try:
        with urlopen(req, timeout=60) as response:
            actual = digest(response.read())
            if response.headers["Docker-Content-Digest"] != actual:
                raise ValueError("Registry manifest digest mismatch")
            return actual
    except HTTPError as error:
        if error.code == 404:
            return None
        raise


def customer_tags(repository):
    prefix = "v" if repository == IMAGE else "operator-"
    refs = command("git", "ls-remote", "--tags", "--refs", "origin", "refs/tags/" + prefix + "*")
    return set(registry_tags(repository)) | {row.split("refs/tags/" + prefix)[1] for row in refs.splitlines()}


def metadata_version(metadata, field):
    match = re.search(rf'^{field}:[ \t]*["\']?([^"\'\s]+)', metadata, re.M)
    if not match:
        raise ValueError(f"Missing {field} in Helm chart metadata")
    return match[1]


def chart_default(version):
    try:
        metadata = command("helm", "show", "chart", "oci://" + CHART, "--version", version)
    except subprocess.CalledProcessError as error:
        raise ValueError(f"Cannot read published chart {version} from {CHART}") from error
    return metadata_version(metadata, "appVersion")


def check_chart(baseline, chart, image):
    baseline_image = chart_default(baseline)
    if not chart:
        if order(image) < order(baseline_image):
            raise ValueError(f"Chart {baseline} requires operator {baseline_image} or newer")
        return

    check_version(customer_tags(CHART), chart)
    if order(chart) <= order(baseline):
        raise ValueError(f"Chart {chart} must be newer than its baseline {baseline}")
    check_default(baseline_image, image, chart)
    previous, following = chart_neighbors(registry_tags(CHART), chart)
    if previous and previous != baseline:
        check_default(chart_default(previous), image, chart)
    if following:
        check_default(image, chart_default(following), following)
