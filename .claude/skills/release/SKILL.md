---
name: release
description: Prepare a draft aether release — create and push a version tag, wait for the release CI, and write the release notes into the draft GitHub release. The user publishes the draft. Use when the user asks to "create a release", "cut a release", "do the next release", "tag a release", or "release vX.Y.Z". For milestones after the release, use the milestones skill.
---

# Release

Prepare the next aether release as a draft. The version comes from the git tag via
`git describe` (`Makefile`), so there is **no version file to change**. The tag is the
source of truth. A push of a `v*.*.*` tag starts `.github/workflows/ci.yaml` →
`_release.yaml`. This workflow builds and signs the artifacts and creates a
**draft GitHub release** with generated notes. You replace those notes with structured
notes. The user publishes the draft. Do not publish it yourself.

The tag is public when you push it. Only the release is a draft.

## Workflow (do in order)

1. **Find the version.** Latest tag: `git tag --sort=-v:refname | head`. The next
   version is usually the lowest open milestone (`gh api repos/{owner}/aether/milestones --jq '.[]|{title,number,open_issues,closed_issues,state}'`).
   If the version is not clear, ask the user.

2. **Examine open milestone issues.** List them:
   `gh issue list --milestone "vX.Y.Z" --state open`. If some are open, **ask the user**
   whether to move them to the next milestone (`gh issue edit <n> --milestone "vNEXT"`),
   remove them from the milestone, or keep them.

3. **Make sure that the local tree is in sync** before you tag:
   run `git fetch --tags`, then `git rev-parse HEAD` must be equal to
   `git rev-parse origin/main`. Tag the commit that is on `origin/main`.

4. **Create and push the annotated tag** (as in earlier releases: annotated, message `Release vX.Y.Z`):
   ```
   git tag -a vX.Y.Z -m "Release vX.Y.Z"
   git push origin vX.Y.Z
   ```
   Bypass the sandbox for the push.

5. **Wait for CI.** Find the run: `gh run list --workflow=ci.yaml --event=push --limit 5`.
   Watch it: `gh run watch <id> --exit-status --interval 30`.
   The `Release` job starts only after lint, tests, CodeQL, and vuln pass.
   - **E2E Validation Tests can fail temporarily** (Docker image pull or network). CI
     retries the job automatically, so continue to watch. If the job stays failed, run
     the failed jobs again: `gh run rerun <id> --failed`. If the command says
     "already running", a retry is in progress. Continue to watch.
     Examine the failure only if the logs show a code or test error, not a pull or
     infrastructure error.

6. **Write the release notes.** Get the generated PR list from the draft:
   `gh release view vX.Y.Z --json body,isDraft --jq .body`. Change it to the house format.
   **Use the previous release as a model**: `gh release view <prev-tag>`. Sections, in
   this order, without empty sections:
   - A one-paragraph summary above `## What's Changed`, as in earlier releases
   - `### Breaking Changes` — PRs with `!` or changed behavior; give the migration effect, `(closes #nnn)`
   - `### Features` — `feat:` PRs
   - `### Bug Fixes` — `fix:` PRs (not `fix(deps)`, which are dependencies)
   - `### Internal & CI` — refactor, docs, ci, test, chore (not dependencies)
   - `### Dependency Updates` — Renovate PRs grouped by component, with the PR numbers
   - `[Full Changelog](.../compare/vPREV...vX.Y.Z)`

   Write the notes to a file, then apply them: `gh release edit vX.Y.Z --notes-file <file>`.
   Do not set `--draft=false`.
   See [REFERENCE.md](REFERENCE.md) for an example and the rules to sort the PRs.

7. **Stop and report.** Make sure that the release is still a draft
   (`gh release view vX.Y.Z --json isDraft,url`). Give the user the URL of the draft.
   Tell the user to publish it in the GitHub UI or with
   `gh release edit vX.Y.Z --draft=false`. The publication starts
   `docs-deploy.yml`, which updates the versioned and the `stable` documentation.
   Publish with a user token. An event from `GITHUB_TOKEN` starts no workflow, so
   then no documentation deploys. In that case, start the deploy by hand:
   `gh workflow run docs-deploy.yml -f tag=vX.Y.Z -f update_stable=true`.
   After the user publishes the release, the milestones skill closes the milestone and
   opens the next one.

   If the user discards the draft, delete the draft and the remote tag, then the local tag:
   `gh release delete vX.Y.Z --yes --cleanup-tag` and `git tag -d vX.Y.Z`.
   Do not tag vX.Y.Z again. The Go module proxy and the checksum database can keep
   the first tag permanently. Use the next patch version for the next attempt.

## Notes

- Owner/repo: `medizininformatik-initiative/aether`.
- CI makes the release artifacts (signed binaries, SBOM, attestations). Do not build or upload them by hand.
- The workflow marks `alpha`/`beta`/`rc` tags as prerelease automatically.
