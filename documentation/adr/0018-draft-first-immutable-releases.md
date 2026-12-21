# 0018. Draft-first releases for immutable GitHub Releases

Status: Accepted, amended by 0023

## Context

The repository has GitHub's immutable releases turned on: once a release is published, its assets and tag can no longer be changed. The release workflow published the release from semantic-release and only then let the `build` jobs attach archives with `gh release upload --clobber` (0004). With immutable releases those uploads fail, and the release stays public without binaries, with a tag that cannot be reused.

## Decision

- semantic-release's GitHub plugin creates the release as a draft (`draftRelease: true` in `release/.releaserc.json`). semantic-release still creates and pushes the tag.
- The `build` jobs upload their archives and `.sha256` files to the draft. `--clobber` stays, so a rerun of a failed leg replaces its assets.
- A final `publish` job runs only when every `build` leg succeeded. It checks that the release is still a draft and holds all eight expected assets, then publishes it through the releases API with `make_latest=legacy`, so a draft published late never becomes Latest over a newer release. Only then does the release become immutable.
- The plugin's comment on released issues and pull requests no longer links the release, because at that point the link points to the unpublished draft.

This amends 0004, whose upload step and "a rerun fills in missing assets" consequence assumed a published, mutable release.

## Consequences

A published release always has its full set of assets; its assets and tag are locked, while its title and notes stay editable. If a build leg fails, the draft stays private: re-run that build job, not the whole workflow, and `publish` runs when it passes. Re-running a failed `release` job would make semantic-release find the existing tag and skip `build` and `publish`. Otherwise delete the draft and its tag by hand: the next release then reuses that version and includes its changes. If the tag is kept instead, the next release starts after it, and those changes appear in no public release notes. Issues and pull requests are commented on when the draft is created, before the release is public. A semantic-release dry run checks only the configuration and the computed version, since it skips tagging, publishing and the success step; the draft, upload and publish path is first exercised by a real release.
