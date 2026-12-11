import json
import os
from subprocess import CalledProcessError
import unittest
from unittest.mock import Mock, patch

import common
import evidence
import request
from versions import check_version


class ReleaseMergeTests(unittest.TestCase):
    def setUp(self):
        self.pr = {
            "number": 17, "merged_at": "2026-12-01T00:00:00Z",
            "base": {"ref": "main"}, "user": {"login": "github-actions[bot]"},
            "head": {"ref": "release/operator-image-2.0.12-42", "sha": "reviewed",
                     "repo": {"full_name": request.REPO}},
        }
        self.enterContext(patch.dict(os.environ, TEST_RUN="51"))
        self.enterContext(patch.object(request, "pages", return_value=[[self.pr]]))
        self.command = self.enterContext(patch.object(request, "command"))

    def test_squash_merge_with_no_rest_merge_commit_sha(self):
        record = {"pr": 17, "head": "reviewed", "mode": "image", "target": "main", "baseline": "2.0.0"}
        self.command.side_effect = ["merged-sha", "", "tree", "tree", "version: 2.0.0"]
        with patch.object(request, "read_request", return_value=record) as read:
            self.assertEqual(request.merged("merged-sha"), dict(record, sha="merged-sha"))
        read.assert_called_once_with(42)
        self.assertEqual(self.command.call_args_list[0].args, (
            "gh", "pr", "view", "17", "--repo", request.REPO,
            "--json", "mergeCommit", "--jq", ".mergeCommit.oid",
        ))

    def test_dispatch_without_evidence(self):
        run = {"head_sha": "merged-sha", "run_attempt": 1, "event": "push"}
        self.enterContext(patch.object(evidence, "verified_run", return_value=run))
        self.enterContext(patch.object(evidence, "run_artifacts", return_value=set()))
        dispatch_api = self.enterContext(patch.object(evidence, "api"))
        output = self.enterContext(patch.object(evidence, "output"))

        self.command.return_value = "merged-sha"
        with self.assertRaisesRegex(ValueError, "no complete WESTest evidence"):
            evidence.dispatch()
        output.assert_not_called()

        self.command.return_value = "another-sha"
        evidence.dispatch()
        output.assert_called_once_with("dispatched", "false")

        self.pr["head"]["ref"] = "ordinary-fix"
        self.command.reset_mock()
        output.reset_mock()
        evidence.dispatch()
        self.command.assert_not_called()
        output.assert_called_once_with("dispatched", "false")
        dispatch_api.assert_not_called()

    def test_selected_branch_merge(self):
        sha = "a" * 40
        target = "jagat/fix-upgrade"
        self.pr["base"]["ref"] = target
        record = {"pr": 17, "head": "reviewed", "mode": "image", "target": target, "baseline": "2.0.0"}
        self.enterContext(patch.object(request, "api", return_value=self.pr))
        self.enterContext(patch.object(request, "read_request", return_value=record))
        self.command.side_effect = [sha, "", "tree", "tree", "version: 2.0.0"]
        self.assertEqual(request.merged(pr_number="17"), dict(record, sha=sha))

        self.pr["base"]["ref"] = "other-branch"
        self.command.side_effect = [sha]
        with self.assertRaisesRegex(ValueError, "Start a fresh preparation request"):
            request.merged(pr_number="17")

    def test_merge_checks_source_chart_instead_of_published_baseline(self):
        record = {"pr": 17, "head": "reviewed", "mode": "both", "target": "main",
                  "baseline": "2.0.0-beta.10", "source_chart": "2.0.0-beta.11"}
        self.enterContext(patch.object(request, "read_request", return_value=record))
        self.command.side_effect = ["merged-sha", "", "tree", "tree", "version: 2.0.0-beta.11"]
        self.assertEqual(request.merged("merged-sha"), dict(record, sha="merged-sha"))
        self.command.side_effect = ["merged-sha", "", "tree", "tree", "version: 2.0.0-beta.10"]
        with self.assertRaisesRegex(ValueError, "Target branch chart changed"):
            request.merged("merged-sha")

    def test_prepare_after_chart_was_never_published(self):
        self.enterContext(patch.dict(os.environ, GITHUB_RUN_ATTEMPT="1", GITHUB_REF_NAME="main",
                                     IMAGE_VERSION="v2.0.0-beta.12", BASELINE_CHART="2.0.0-beta.10",
                                     GITHUB_RUN_ID="42", GITHUB_ACTOR_ID="11", WATCHTOWER_PIN=""))
        source = self.enterContext(patch.object(request, "CHART_FILE"))
        source.read_text.return_value = "version: 2.0.0-beta.11"
        self.enterContext(patch.object(request, "manifest_digest", return_value=None))
        self.enterContext(patch.object(request, "customer_tags", return_value=set()))
        self.enterContext(patch.object(request, "replace"))
        self.enterContext(patch.object(request, "previous_request", return_value=None))
        chart_default = self.enterContext(patch.object(common, "chart_default", return_value="2.0.0-beta.10"))
        self.enterContext(patch.object(common, "customer_tags", return_value={"2.0.0-beta.10"}))
        self.enterContext(patch.object(common, "registry_tags", return_value=["2.0.0-beta.10"]))
        pr_api = self.enterContext(patch.object(request, "api", return_value={"number": 17, "html_url": "release-pr"}))
        request_file = Mock()
        self.enterContext(patch.object(request, "Path", return_value=request_file))
        self.enterContext(patch("builtins.print"))
        self.command.return_value = "nonempty"
        for mode, chart in [("image", ""), ("both", "2.0.0-beta.12")]:
            with self.subTest(mode=mode), patch.dict(os.environ, MODE=mode, CHART_VERSION=chart):
                request.prepare()
                chart_default.assert_called_with("2.0.0-beta.10")
                record = json.loads(request_file.write_text.call_args.args[0])
                self.assertEqual(record["source_chart"], "2.0.0-beta.11")
                self.assertEqual(record["baseline"], "2.0.0-beta.10")
                self.assertIn("2.0.0-beta.10", pr_api.call_args.kwargs["body"]["body"])

    def test_recovery_chart_must_advance_the_branch_version(self):
        self.enterContext(patch.dict(os.environ, GITHUB_RUN_ATTEMPT="1", GITHUB_REF_NAME="main",
                                     IMAGE_VERSION="v2.0.0-beta.13", BASELINE_CHART="2.0.0-beta.10",
                                     MODE="both"))
        source = self.enterContext(patch.object(request, "CHART_FILE"))
        source.read_text.return_value = "version: 2.0.0-beta.12"
        self.enterContext(patch.object(request, "customer_tags", return_value=set()))
        registry = self.enterContext(patch.object(request, "manifest_digest", return_value=None))
        for chart in ("2.0.0-beta.11", "2.0.0-beta.12"):
            with self.subTest(chart=chart), patch.dict(os.environ, CHART_VERSION=chart):
                with self.assertRaisesRegex(ValueError, "must be newer than the branch chart 2.0.0-beta.12"):
                    request.prepare()
        registry.assert_not_called()
        self.command.assert_not_called()

    def test_published_baseline_requires_a_valid_fallback_for_unpublished_chart(self):
        with patch.object(request, "manifest_digest", return_value=None):
            with self.assertRaisesRegex(ValueError, "Published chart to test against"):
                request.published_baseline("2.0.0-beta.11", "")
            with self.assertRaisesRegex(ValueError, "Invalid v2 release version"):
                request.published_baseline("2.0.0-beta.11", "nightly")
        with patch.object(request, "manifest_digest", return_value="digest"):
            self.assertEqual(request.published_baseline("2.0.0-beta.11", ""), "2.0.0-beta.11")
            with self.assertRaisesRegex(ValueError, "already published"):
                request.published_baseline("2.0.0-beta.11", "2.0.0-beta.10")
        self.enterContext(patch.object(common, "command", side_effect=CalledProcessError(1, "helm")))
        with self.assertRaisesRegex(ValueError, "Cannot read published chart 2.0.0-beta.9"):
            request.check_chart("2.0.0-beta.9", "", "2.0.0-beta.12")

    def test_duplicate_request_matches_exact_version_and_mode(self):
        self.pr["html_url"] = "release-pr"
        for mode in ("", "chart-"):
            prefix = f"release/operator-image-{mode}2.0.0-"
            for prerelease in ("beta.1", "rc.1"):
                self.pr["head"]["ref"] = f"{prefix}{prerelease}-42"
                self.assertIsNone(request.previous_request(prefix, "main"))
            self.pr["head"]["ref"] = prefix + "42"
            self.assertEqual(request.previous_request(prefix, "main"), "release-pr")

    def test_older_minor_hotfix(self):
        tags = {"1.45.0", "2.0.11", "2.1.0", "2.0.99-nightly-20261211"}
        check_version(tags, "2.0.12")
        with self.assertRaisesRegex(ValueError, "must be newer than 2.0.11"):
            check_version(tags, "2.0.11")
