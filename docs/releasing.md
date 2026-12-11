# Releasing Operator v2

- **Image only** (`image`) for a fix that works with the published chart.
  Customers can pick up the fix by setting `wandb-operator.image.tag`.
- **Chart + Image** (`both`) when the chart changes or you want a new default
  image. Use this for changes to Kubernetes permissions or startup arguments.

## Follow a release

Start **Release operator image** or **Release operator chart and image** in
GitHub Actions. Under **Use workflow from**, select the branch to release.

```mermaid
flowchart TD
    request["`**1.** GitHub Actions opens a **release PR** with the proposed versions`"]
    merge["`**2.** Review and merge the PR into the **selected branch**`"]
    test["`**3.** Release Test builds the merged commit and runs **Nightly WESTest**`"]
    approve["`**4.** An on-prem team member *other than the requester* approves publication`"]
    image["`**5.** Publish the tested **image** for use with the existing chart`"]
    both["`**5.** Publish the tested **image** and the **chart** that installs it by default`"]

    request -->|PR checks pass| merge
    merge --> test
    test -->|All scenarios pass| approve
    approve -->|Image only| image
    approve -->|Chart + Image| both
```

## Notes

- **Step 1:** GitHub Actions records who requested the release. The PR branch starts with `release/operator-image-` or `release/operator-image-chart-` and ends with the operator version and run ID.
- **Step 2:** Someone with write access selects **Approve workflows to run** on the PR to start its checks.
- **Step 3:** WESTest runs from `main` and tests the exact commit merged into the selected branch. Its GCP scenarios use `westest-gcp` in `playground-111`.
- **Step 4:** This is the only deployment approval. A member of `@wandb/on-prem-team` other than the requester approves `operator-release`.
- **Step 5:** After approval, the job runs automatically in `operator-release-publish`. It tags the image that passed WESTest and creates the GitHub Release.

## Where the artifacts live

We publish both artifacts to **Google Artifact Registry**, in the
`wandb-production` project and the `public` repository.

| Artifact | Registry location |
| --- | --- |
| Operator image | `us-docker.pkg.dev/wandb-production/public/wandb/operator:<operator-version>` |
| Helm chart | `oci://us-docker.pkg.dev/wandb-production/public/wandb/charts/operator` |

WESTest pulls the image and test chart from these paths using development
tags. After approval, the publisher adds the release tag to the same image
digest (the identifier for the exact build that passed).

## Choosing release versions

Enter the full operator Git tag, including the `v`. For **Chart + Image**,
also enter the Helm chart version without a `v`. The chart and image can
have different minor and beta numbers.

Suppose you start with chart `2.0.0-beta.10` and image `2.0.0-beta.12`.

| What you want to ship | What to enter | What customers get |
| --- | --- | --- |
| Next beta chart and image | Enter `v2.0.0-beta.13` and chart `2.0.0-beta.11`. | Chart `2.0.0-beta.11` installs image `2.0.0-beta.13`. |
| Go straight to GA | Enter `v2.0.0` and chart `2.0.0`. | Chart `2.0.0` installs image `2.0.0`. You can skip further betas and the RC. |
| First image fix after GA | Enter `v2.0.1` in **Release operator image**. | Image `2.0.1` is available as an override. Chart `2.0.0` still installs `2.0.0` by default. |
| Next chart and image | Enter `v2.0.2` and chart `2.0.1`. | Chart `2.0.1` installs image `2.0.2`. |

A stable chart must install a stable image. Each new chart must also keep or
advance the previous chart's default image. To find a chart's default, read
its `appVersion`. To find the chart tested with a later image-only release,
read that image's GitHub Release notes.

Each version must advance within its own minor series. V1, nightly, and dev
tags do not affect this check. If `v2.1.0` is out and your 2.0 fix is on
`jagat/fix-upgrade`, select that branch and request `v2.0.12`. The release
includes the code on that branch. The branch needs the release workflow files.

## Steps 1–3. Request, merge and test

1. Open **Actions**, select one of the two release workflows, and click
   **Run workflow**. Select the branch and enter the versions.
   Enable **Update Watchtower** only when you want a new Watchtower binary.
2. On the generated PR, someone with write access selects **Approve workflows
   to run** to start CI. Review the operator version, tested chart and Watchtower
   pin, then merge into the selected branch once the checks pass. If the bot's
   commit needs an edit or update,
   request a fresh release.
3. Follow **Release Test** on `main`. Both workflows run the full
   [Nightly WESTest suite](nightly-westest-testing.md). For **Image only**, the
   upgrade test uses the published chart with the old image, then a copy of that
   chart with the new image. For **Chart + Image**, it upgrades from the
   published chart to the new chart and image. By default, WESTest uses the
   chart version on the branch before the release PR.

WESTest tests one release at a time. A run can take most of a day, so several
requests can wait days. The release queue holds up to 100 pending runs.
Ordinary nightlies run separately. On the same branch, a new nightly replaces
an older waiting nightly and lets the active run finish.
[Actions limits](https://docs.github.com/en/actions/reference/limits)

## Steps 4–5. Approve and publish

4. After WESTest passes, a member of `@wandb/on-prem-team` opens **Publish
   operator release**. Check the requester, branch, commit, versions, digests and
   WESTest run in the summary, then select **Review deployments →
   operator-release → Approve and deploy**. For **Image only**, the chart is
   marked *test only*.

   If Alice requests and Bob merges, Bob can approve publication. Alice can
   review or merge the PR, but her publication approval stops the run. GitHub
   Actions starts the publish run, so the job checks the approver's account ID
   against the original requester's.
5. The publisher takes one approved release at a time. It rechecks the approval
   and versions before writing. The CI service account publishes to Artifact
   Registry. The job uses GitHub's built-in token to create the Git tags and
   GitHub Release.

Check the **GitHub Release** for the image, exact chart tested and test run.
Operator Git tags use `v<version>`. Chart Git tags use `operator-<version>`.
Helm takes the plain chart version.

For an image-only fix, use the version pair from its release note:

```sh
helm upgrade RELEASE oci://us-docker.pkg.dev/wandb-production/public/wandb/charts/operator \
  --namespace NAMESPACE --version TESTED_CHART -f values.yaml \
  --set-string wandb-operator.image.tag=OPERATOR_VERSION
```

Supply your installed release name, namespace and values file. Helm runs the
CRD installer before updating the operator. Keep the image at or above the
chart's default to avoid applying older schemas. When moving to a chart that
includes the fix, remove the override and reapply your values file.
`--reuse-values` can retain an earlier pin.

## Recover

- **Preparation failed or the PR was edited:** Close the old release PR if
  one is open, then start a new request. Each request gets its own branch.
- **The branch's chart was never published:** If a release PR bumped the chart
  to `2.0.0-beta.11` and publication stopped, enter `2.0.0-beta.10` in
  **Published chart to test against**, assuming that was the last chart you
  published for this branch. In the chart version field, enter a version
  higher than the branch's version, such as `2.0.0-beta.12`.
- **WESTest failed:** Inspect the failing scenario and rerun failed jobs for
  the same candidate. Source or artifact changes require a new test run.
- **Release Test did not start:** On `main`, run **Release Test** and enter
  the merged release PR number.
- **Publication stopped before writing:** Once the cause is fixed, use
  **Dispatch publication → Run workflow** on `main` with the successful
  **Release Test** run ID. The new publishing run requires fresh approval.
- **A release tag or artifact already exists:** Check Artifact Registry and
  GitHub to see what was published. If publication was partial, start a new
  release request with fresh versions. The publisher stops if it finds any
  of the requested tags or the GitHub Release already in use.

Approval governs the official publisher. Nightly and internal builds can also
write to the same registry using existing CI credentials. Manually dispatched
nightly builds can run from development branches. The publisher checks for
unexpected customer tags before writing.

<details>
<summary>Repository settings for maintainers</summary>

Release tests reuse the existing `westest-gcp` environment. The release
workflow adds `operator-release` for approval and `operator-release-publish`
for publishing. Preparation uses `GITHUB_TOKEN`. Its
`group: operator-release-prepare` setting only queues requests.

Restrict both release environments to the selected **branch** `main`
and allow no tag deployments. Configure these settings before enabling releases.

| Environment | Reviewers | Environment secrets |
| --- | --- | --- |
| `operator-release` | On-prem team, prevent self-review, disable administrator bypass | None |
| `operator-release-publish` | None | None |

Enable **Allow GitHub Actions to create and approve pull requests** in the
repository's Actions settings. Preparation uses `GITHUB_TOKEN` to push the
release branch and open the PR. The existing WESTest App reads Watchtower.
The publish job uses `contents: write` on its built-in token.

Require **Release workflow policy** and **review from Code Owners** on main.
The [`operator-v2-tags` ruleset](https://github.com/wandb/operator/rules/29058007)
under **Settings → Rules → Rulesets** restricts creation of `v2.*` tags.
Once the old tag-triggered publisher is retired, resolve that creation
restriction before the first automated release. Keep tag updates and deletion
protected separately.

</details>
