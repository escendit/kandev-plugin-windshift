# 0003: Release commits are pushed by a GitHub App that bypasses main's checks

- Status: accepted
- Date: 2026-12-07
- Issue: [#43](https://github.com/escendit/kandev-plugin-windshift/issues/43)

## Context

The release workflow (`.github/workflows/release.yml`, `workflow_dispatch`)
bumps `manifest.yaml`, `Makefile` and `CHANGELOG.md`, runs the full checks,
commits `release: x.y.z` and pushes it to `main`. The `Default` ruleset on
`main` requires the *Tidy, format, vet, and test* and *Build plugin packages*
checks. The release commit is a new SHA with no check runs, so the push was
rejected (GH013) and 0.6.0 was not published.

The push used `GITHUB_TOKEN`. The built-in GitHub Actions identity cannot be
added to a ruleset bypass list.

## Decision

- A dedicated GitHub App, `escendit-release` (app ID 6102356), is installed
  on this repository with **Contents: read and write** only, and is on the
  `main` ruleset's bypass list (mode *always*). Its client ID is the
  repository variable `RELEASE_APP_CLIENT_ID`; its private key is the
  secret `RELEASE_APP_PRIVATE_KEY`.
- The bypass token never sits in git config while dependency code runs. The
  `prepare` job checks out `main` with `persist-credentials: false`, runs the
  checks, and only then mints an app token with
  `actions/create-github-app-token`. Only the push step gets the token, and
  it pushes to an explicit `https://x-access-token:…@github.com/…` URL. (If the
  token went to `actions/checkout`, it would sit in `.git/config` during
  `npm ci` and `make test`, and any dependency could push to `main` without
  checks.) The repository is public, so `git ls-remote` in the version check
  needs no credentials.
- Release commits are authored by `escendit-release[bot]`
  (`366125712+escendit-release[bot]@users.noreply.github.com`).
- `prepare` keeps `contents: read` for `GITHUB_TOKEN`. All writes go through
  the app token.
- Dry runs also mint the token, so they check the app setup.
- **The tag push is the only publish path.** Unlike `GITHUB_TOKEN` pushes,
  app-token pushes trigger workflows, so pushing `vX.Y.Z` starts this
  workflow's `publish` job in a second run. The dispatch run no longer
  publishes; otherwise two runs would race to create the same release. The
  release commit on `main` starts nothing, since no workflow runs on pushes
  to `main`.
- `scripts/test-release-workflow.sh` (part of `make test`) guards these
  rules.

## Alternatives considered

- **Push the tag with `GITHUB_TOKEN` and publish in the dispatch run.**
  It keeps one run, but mixes two credentials in one step and depends on
  `GITHUB_TOKEN` pushes not triggering workflows.
- **No bypass: open a release PR, or derive the version from the tag.**
  No credential could then write unchecked commits to `main`. A release PR
  needs a merge step (a person, or auto-merge with more app permissions).
  Deriving the version from the tag means reworking the versioned files and
  `scripts/verify-release-version.sh`. Both are much larger changes.

## Consequences

- Anyone who can run workflows with the app's private key can push to `main`
  without checks. Keep the app limited to this repository with Contents
  read/write only, and rotate the key if it may have leaked.
- Everyone else, including PR merges, still needs both required checks. Only
  the app and organization admins bypass them.
- A release shows up as two runs: the dispatch run (commit and tag), then
  the tag run (verify and publish). The concurrency group is per event
  (`plugin-release-<event>`). A group keeps only one pending run, and a new
  one cancels it, so with a shared group a second dispatch could cancel a
  pending publish. If the tag run does not start, re-run it from the tag or
  push the tag again.
- If the push is still rejected with the app on the bypass list (for
  example, an organization ruleset also targets `main`), add the app to that
  ruleset's bypass list too.
