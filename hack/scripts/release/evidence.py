"""Verify upstream Actions records before requesting or exercising publication approval."""

import json
import os
from pathlib import Path
import runpy
import sys
import time

from common import CHART, IMAGE, REPO, api, artifact, digest, manifest_digest, number, output, pages, verified_run
from request import merged, merged_release_pr, read_request

BOT_ID = 41898282  # github-actions[bot] on github.com
TEST_EVENTS = ("push", "workflow_dispatch")


def run_artifacts(run_id):
    batches = pages(f"actions/runs/{run_id}/artifacts?per_page=100")
    return {row["name"] for batch in batches for row in batch["artifacts"] if not row["expired"]}


def dispatch():
    test_id = number(os.environ["TEST_RUN"])
    test = verified_run(test_id, "release-test.yaml", TEST_EVENTS)
    names = run_artifacts(test_id)
    if f"evidence-{test_id}-{test['run_attempt']}" not in names:
        if test["event"] == "workflow_dispatch" or merged_release_pr(test["head_sha"]) is not None:
            raise ValueError("Release merge has no complete WESTest evidence")
        output("dispatched", "false")
        return
    dispatcher = number(os.environ["GITHUB_RUN_ID"])
    reply = api("actions/workflows/release.yaml/dispatches", method="POST",
                body={"ref": "main", "inputs": {"dispatcher_run": str(dispatcher), "test_run": str(test_id)}})
    receipt = dict(dispatcher=dispatcher, test=test_id, publisher=number(reply["workflow_run_id"]))
    Path("receipt.json").write_text(json.dumps(receipt))
    output("dispatched", "true")


def verify_dispatch(test_id):
    if os.environ["GITHUB_RUN_ATTEMPT"] != "1":
        raise ValueError("Start a new publishing run.")
    if (os.environ["GITHUB_ACTOR"] != "github-actions[bot]" or
            number(os.environ["GITHUB_ACTOR_ID"]) != BOT_ID or os.environ["GITHUB_REF"] != "refs/heads/main"):
        raise ValueError("Only the release dispatcher on main can start publication")
    dispatcher = number(os.environ["DISPATCHER_RUN"])
    for _ in range(40):
        run = api(f"actions/runs/{dispatcher}")
        if run["path"] != ".github/workflows/dispatch-publication.yaml" or run["head_branch"] != "main":
            raise ValueError("Wrong dispatcher workflow or branch")
        if run["status"] == "completed":
            break
        time.sleep(3)
    if run["event"] not in ("workflow_dispatch", "workflow_run"):
        raise ValueError("Unexpected dispatcher event")
    verified_run(dispatcher, "dispatch-publication.yaml", run["event"])
    receipt = json.loads(artifact(dispatcher, f"dispatch-{dispatcher}-{run['run_attempt']}")["receipt.json"])
    if receipt != dict(dispatcher=dispatcher, test=test_id, publisher=number(os.environ["GITHUB_RUN_ID"])):
        raise ValueError("Dispatcher receipt belongs to another run")


def verify_scenarios(test_id, names, evidence):
    matrix = runpy.run_path(str(Path(__file__).resolve().parents[1] / "nightly-westest-matrix.py"))
    scenarios = matrix["LOCAL_SCENARIOS"] + [r["scenario"] for r in matrix["CLOUD_SCENARIOS"]]
    for scenario in scenarios:
        prefix = f"westest-{scenario}-{test_id}-"
        attempts = [number(n[len(prefix):]) for n in names if n.startswith(prefix)]
        if not attempts:
            raise ValueError(f"Missing scenario: {scenario}")
        name = prefix + str(max(attempts))
        summary = json.loads(artifact(test_id, name)["summary.json"])
        expected = {"scenario": scenario, "exit_code": 0, "operator_version": evidence["test_chart"],
                    "app_version": evidence["app"], "app_manifest_digest": evidence["manifest"]}
        if scenario == "local-kind-operator-upgrade":
            expected["operator_from_version"] = evidence["request"]["baseline"]
        if any(summary.get(k) != v for k, v in expected.items()):
            raise ValueError(f"Wrong candidate or failed scenario: {name}")


def candidate():
    test_id = number(os.environ["TEST_RUN"])
    verify_dispatch(test_id)
    run = verified_run(test_id, "release-test.yaml", TEST_EVENTS)
    evidence = json.loads(artifact(test_id, f"evidence-{test_id}-{run['run_attempt']}")["evidence.json"])
    request = merged(run["head_sha"]) if run["event"] == "push" else merged(pr_number=evidence["request"]["pr"])
    if not request or evidence["sha"] != request.pop("sha") or evidence["request"] != request:
        raise ValueError("Merged request and WESTest evidence differ")
    names = run_artifacts(test_id)
    verify_scenarios(test_id, names, evidence)
    test_chart = evidence["test_chart"]
    attempt = number(test_chart.rsplit(".", 1)[-1])
    if test_chart != f"2.0.0-dev.test.{test_id}.{attempt}":
        raise ValueError("Test chart belongs to another run")
    files = artifact(test_id, f"stage-{test_id}-{attempt}")
    stage = json.loads(files["stage.json"])
    if (stage["sha"] != evidence["sha"] or stage["test_chart"] != test_chart or
            manifest_digest(CHART, test_chart) != stage["test_chart_digest"] or
            manifest_digest(IMAGE, stage["test_image"]) != stage["image_digest"]):
        raise ValueError("Staged artifacts changed after testing")
    if request["mode"] == "both":
        if digest(files["final.tgz"]) != stage["package_digest"]:
            raise ValueError("Wrong customer chart package")
        Path("final.tgz").write_bytes(files["final.tgz"])
    return dict(request=request, stage=stage, test_run=test_id, app=evidence["app"], manifest=evidence["manifest"])


def independent_reviewer(reviews, requester):
    matches = [r for r in reviews if any(e["name"] == "operator-release" for e in r["environments"])]
    if (len(matches) != 1 or matches[0]["state"] != "approved" or
            matches[0]["user"]["type"] != "User" or matches[0]["user"]["id"] == requester):
        raise ValueError("An independent human must approve this publication")
    return matches[0]["user"]["id"]


def verify_approval(request):
    original = read_request(request["prepare_run"])
    if request != original:
        raise ValueError("Requester record changed")
    return independent_reviewer(api(f"actions/runs/{number(os.environ['GITHUB_RUN_ID'])}/approvals"),
                                original["requester"])


def inspect():
    result = candidate()
    request, stage = result["request"], result["stage"]
    requester = api(f"actions/runs/{request['prepare_run']}")["actor"]["login"]
    with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as file:
        print(f"### Release PR #{request['pr']}\n\nRequested by @{requester} ({request['requester']})\n", file=file)
        for key, value in [("Mode", request["mode"]), ("Branch", request["target"]),
                           ("Commit", stage["sha"]), ("Operator", request["image"]),
                           ("Image digest", stage["image_digest"]), ("Baseline chart", request["baseline"]),
                           ("Test chart", stage["test_chart"]), ("Test chart digest", stage["test_chart_digest"]),
                           ("Customer chart", request["chart"] or "test only"), ("Package SHA-256", stage["package_digest"] or "n/a")]:
            print(f"- {key}: `{value}`", file=file)
        print(f"\n[Full WESTest run](https://github.com/{REPO}/actions/runs/{result['test_run']})", file=file)
    output("prepare_id", request["prepare_run"])


if __name__ == "__main__":
    if sys.argv[1] == "dispatch":
        dispatch()
    elif sys.argv[1] == "inspect":
        inspect()
    elif sys.argv[1] == "approve":
        verify_approval(read_request(number(os.environ["PREPARE_RUN"])))
    elif sys.argv[1] == "authorize":
        result = candidate()
        result["reviewer"] = verify_approval(result["request"])
        Path("authorized.json").write_text(json.dumps(result))
