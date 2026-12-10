---
name: milestones
description: Manage aether milestones after a release is published — close the milestone of the release, and open the next milestone so that two future milestones stay open. Use when the user asks to "close the milestone", "open the next milestone", "do the milestones", or after the user publishes a release that the release skill prepared.
---

# Milestones

Close the milestone of a published aether release and keep two future milestones open.
Owner/repo: `medizininformatik-initiative/aether`.

## Workflow (do in order)

1. **Find the milestone.** The milestone title is the release version (`vX.Y.Z`). If the
   user gives no version, use the latest tag: `git tag --sort=-v:refname | head -1`.
   Get the milestone number:
   `gh api repos/{owner}/aether/milestones --jq '.[]|{title,number,open_issues,closed_issues,state}'`.

2. **Make sure that the release is published.** Run
   `gh release view vX.Y.Z --json isDraft --jq .isDraft`. If the result is `true`, or if
   there is no release, stop and ask the user. Do not close the milestone of a draft release.

3. **Examine open issues.** List them: `gh issue list --milestone "vX.Y.Z" --state open`.
   If some are open, **ask the user** whether to move them to the next milestone
   (`gh issue edit <n> --milestone "vNEXT"`), remove them from the milestone, or close
   the milestone with the open issues.

4. **Close the milestone.** Get the count of open issues:
   `gh api repos/{owner}/aether/milestones/<number> --jq '{title,open_issues}'`.
   If `open_issues` is 0, or if the user agreed in step 3, close it:
   `gh api -X PATCH repos/{owner}/aether/milestones/<number> -f state=closed`.

5. **Keep two future milestones open.** List the open milestones:
   `gh api repos/{owner}/aether/milestones --jq '.[]|select(.state=="open")|.title'`.
   The rule: **two open milestones after the released version**. If fewer than two are
   open, take the **highest open milestone** and increase its minor version by one
   (`v0.6.0` → `v0.7.0`). Then create it:
   `gh api -X POST repos/{owner}/aether/milestones -f title="vX.Y.Z"`.
   Do this again until two are open. If two or more are open, do nothing.
