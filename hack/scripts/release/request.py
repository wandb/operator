"""Prepare a release PR or resolve the authenticated request for a squash merge."""

import json
import os
from pathlib import Path
import re
import sys
from urllib.parse import quote

from common import (
    CHART, IMAGE, REPO, api, artifact, check_chart, command, customer_tags, manifest_digest,
    metadata_version, number, output, pages, verified_run,
)
from versions import check_version, order

PREFIX = "release/operator-image-"
WORKFLOWS = {"image": "release-image.yaml", "both": "release-chart-and-image.yaml"}
CHART_FILE = Path("deploy/operator/Chart.yaml")
VALUES = Path("deploy/operator/values.yaml")


def replace(path, pattern, value):
    content, count = re.subn(pattern, lambda m: m[1] + value, path.read_text(), flags=re.M)
    if count != 1:
        raise ValueError(f"Expected exactly one pin for {pattern} in {path}")
    path.write_text(content)


def authenticate_git():
    command("gh", "auth", "setup-git")
    command("git", "config", "user.name", "W&B release automation")
    command("git", "config", "user.email", "release-automation@users.noreply.github.com")


def previous_request(branch_prefix, target):
    branch_pattern = re.compile(re.escape(branch_prefix) + r"[1-9][0-9]*")
    for batch in pages(f"pulls?state=open&base={quote(target, safe='')}&per_page=100"):
        for pr in batch:
            head = pr["head"]
            if (not branch_pattern.fullmatch(head["ref"]) or pr["user"]["login"] != "github-actions[bot]"
                    or head["repo"]["full_name"] != REPO):
                continue
            return pr["html_url"]
    return None


def published_baseline(source_chart, fallback):
    order(source_chart)
    if manifest_digest(CHART, source_chart) is not None:
        if fallback:
            raise ValueError(f"Chart {source_chart} is already published. Leave 'Published chart to test against' blank.")
        return source_chart
    if not fallback:
        raise ValueError(f"Chart {source_chart} is not published. Enter a version in 'Published chart to test against'.")
    order(fallback)
    return fallback


def prepare():
    if os.environ["GITHUB_RUN_ATTEMPT"] != "1":
        raise ValueError("Start a new preparation request")
    mode = os.environ["MODE"]
    if mode not in ("image", "both"):
        raise ValueError("Invalid release mode")
    target = os.environ["GITHUB_REF_NAME"]
    tag = os.environ["IMAGE_VERSION"].strip()
    if not tag.startswith("v"):
        raise ValueError("Enter the full v2 operator Git tag, such as v2.0.1")
    image = tag[1:]
    check_version(customer_tags(IMAGE), image)
    source_chart = metadata_version(CHART_FILE.read_text(), "version")
    chart = os.environ["CHART_VERSION"].strip()
    if (mode == "both") != bool(chart):
        raise ValueError("Enter a chart version only for Chart + Image")
    if chart and order(chart) <= order(source_chart):
        raise ValueError(f"Chart {chart} must be newer than the branch chart {source_chart}")
    baseline = published_baseline(source_chart, os.environ.get("BASELINE_CHART", "").strip())
    check_chart(baseline, chart, image)
    run_id = number(os.environ["GITHUB_RUN_ID"])
    prefix = f"{PREFIX}{'chart-' if chart else ''}{image}-"
    authenticate_git()
    duplicate = previous_request(prefix, target)
    if duplicate:
        raise ValueError(f"Release PR already open: {duplicate}. Use it or close it before requesting again.")
    branch = prefix + str(run_id)
    command("git", "switch", "-c", branch)
    if chart:
        replace(CHART_FILE, r"^(version: ).*$", chart)
        replace(CHART_FILE, r"^(appVersion: ).*$", json.dumps(image))
        replace(VALUES, r"(?s)(^wandb-operator:\n  image:\n    repository: [^\n]+\n    tag: )[^\n]+", image)
    pin = os.environ.get("WATCHTOWER_PIN", "")
    if pin:
        if not re.fullmatch(r"v\d+\.\d+\.\d+", pin):
            raise ValueError("Expected a stable Watchtower release")
        replace(Path("Makefile"), r"^(WATCHTOWER_VERSION \?= ).*$", pin)
    # Give squash merge and review a concrete diff when the image has no tracked pin.
    if not command("git", "status", "--porcelain"):
        path = Path(".github/release-request.json")
        path.write_text(json.dumps({"image": image, "prepare_run": run_id}, indent=2) + "\n")
        command("git", "add", str(path))
    command("git", "add", "-u")
    title = f"chore(release): Operator {image}"
    command("git", "commit", "-m", title)
    head = command("git", "rev-parse", "HEAD")
    command("git", "push", "origin", "HEAD:refs/heads/" + branch)
    body = f"Releasing Operator {image}\n\n"
    body += f"Includes chart {chart}. Upgrade from chart {baseline}." if chart else f"Image only. Uses chart {baseline}."
    if pin:
        body += f" Updates Watchtower to {pin}."
    pr = api("pulls", method="POST", body={"title": title, "head": branch, "base": target, "body": body})
    record = dict(mode=mode, image=image, chart=chart, baseline=baseline, source_chart=source_chart,
                  head=head, target=target,
                  pr=pr["number"], prepare_run=run_id, requester=number(os.environ["GITHUB_ACTOR_ID"]))
    Path("request.json").write_text(json.dumps(record))
    print(pr["html_url"])


def read_request(run_id):
    record = json.loads(artifact(run_id, f"request-{run_id}-1")["request.json"])
    run = verified_run(run_id, WORKFLOWS[record["mode"]], "workflow_dispatch", branch=record["target"])
    if (run["run_attempt"] != 1 or record["requester"] != run["actor"]["id"]
            or record["prepare_run"] != int(run_id)):
        raise ValueError("Preparation identity mismatch")
    return record


def merge_commit(pr):
    return command("gh", "pr", "view", str(number(pr["number"])), "--repo", REPO,
                   "--json", "mergeCommit", "--jq", ".mergeCommit.oid")


def merged_release_pr(sha):
    matches = []
    for batch in pages(f"commits/{sha}/pulls?per_page=100"):
        for pr in batch:
            if not (pr["merged_at"] and pr["base"]["ref"] == "main" and pr["head"]["ref"].startswith(PREFIX)):
                continue
            # The REST PR response no longer includes the merge commit.
            if merge_commit(pr) == sha:
                matches.append(pr)
    if not matches:
        return None
    pr, = matches
    return pr


def merged(sha=None, pr_number=None):
    pr = api(f"pulls/{number(pr_number)}") if pr_number else merged_release_pr(sha)
    if pr is None:
        return None
    if (not pr["merged_at"] or not pr["head"]["ref"].startswith(PREFIX)
            or pr["user"]["login"] != "github-actions[bot]"
            or pr["head"]["repo"]["full_name"] != REPO):
        raise ValueError("Wrong release PR author or repository")
    if pr_number:
        sha = merge_commit(pr)
        if not re.fullmatch(r"[a-f0-9]{40}", sha):
            raise ValueError("Missing release PR merge commit")
    run_id = number(pr["head"]["ref"].rsplit("-", 1)[1])
    record = read_request(run_id)
    if (record["pr"] != pr["number"] or record["head"] != pr["head"]["sha"]
            or record["target"] != pr["base"]["ref"]):
        raise ValueError("Release PR was edited. Start a fresh preparation request.")
    # Compare Git trees so whitespace-sensitive Helm and YAML edits are covered.
    command("git", "fetch", "--no-tags", "origin", f"refs/pull/{number(pr['number'])}/head", sha)
    expected = command("git", "merge-tree", "--write-tree", sha + "^", record["head"])
    if command("git", "rev-parse", sha + "^{tree}") != expected:
        raise ValueError("Merged changes differ from generated release request")
    source_chart = metadata_version(command("git", "show", sha + "^:" + str(CHART_FILE)), "version")
    if source_chart != record.get("source_chart", record["baseline"]):
        raise ValueError("Target branch chart changed. Start a fresh release request.")
    return dict(record, sha=sha)


if __name__ == "__main__":
    if sys.argv[1] == "prepare":
        prepare()
    elif sys.argv[1] == "merged":
        result = merged(os.environ["GITHUB_SHA"], os.environ.get("RELEASE_PR"))
        if result:
            output("sha", result.pop("sha"))
            for key in ("mode", "baseline", "image", "chart"):
                output(key, result[key])
            output("request", json.dumps(result))
