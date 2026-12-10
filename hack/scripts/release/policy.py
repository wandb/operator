"""Check which jobs can enter credential environments on every PR."""

import ast
from pathlib import Path

import yaml


def validate(root):
    expected = {"operator-release-publish": ("release.yaml", "publish"),
                "operator-release": ("release.yaml", "approve")}
    found = set()
    for path in (root / ".github/workflows").glob("*"):
        if path.suffix not in (".yaml", ".yml"):
            continue
        jobs = yaml.safe_load(path.read_text())["jobs"]
        for job_id, job in jobs.items():
            if "environment" not in job:
                continue
            env = job["environment"]
            if isinstance(env, dict):
                env = env["name"]
            location = (path.name, job_id)
            if "${{" in env:
                if location != ("nightly.yaml", "cloud-test") or env != "${{ matrix.environment }}":
                    raise ValueError(f"Unreviewed dynamic environment: {location}")
                if job["strategy"]["matrix"] != "${{ fromJSON(needs.setup.outputs.cloud_matrix) }}":
                    raise ValueError("Unexpected WESTest matrix source")
                continue
            env = env.lower()
            if env in expected:
                if location != expected[env]:
                    raise ValueError(f"{location} cannot enter {env}")
                found.add(env)
            if env == "operator-release-publish":
                if job["needs"] != "approve" or "if" in job or job.get("continue-on-error"):
                    raise ValueError("Publish must directly require a successful approval")
                steps = job["steps"]
                auth = next(s for s in steps if s.get("run") == "python3 hack/scripts/release/evidence.py authorize")
                if "if" in auth or auth.get("continue-on-error"):
                    raise ValueError("Publication authorization must succeed")
                index = steps.index(auth)
                if index != 1 or not steps[0].get("uses", "").startswith("actions/checkout@"):
                    raise ValueError("Only checkout may precede authorization")
            if env == "operator-release" and ("if" in job or job.get("continue-on-error")):
                raise ValueError("Independent approval cannot be skipped")
    if found != set(expected):
        raise ValueError("Missing release environment binding")
    tree = ast.parse((root / "hack/scripts/nightly-westest-matrix.py").read_text())
    scenarios = next(ast.literal_eval(n.value) for n in tree.body if isinstance(n, ast.Assign)
                     and isinstance(n.targets[0], ast.Name) and n.targets[0].id == "CLOUD_SCENARIOS")
    if any(s["environment"] not in ("westest-aws", "westest-gcp") for s in scenarios):
        raise ValueError("Cloud matrix selects an unauthorized environment")


if __name__ == "__main__":
    validate(Path.cwd())
