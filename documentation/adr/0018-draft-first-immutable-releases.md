# 0018. Draft-first releases for immutable GitHub Releases

Status: Accepted

## Context

The repository has GitHub's immutable releases turned on: once a release is published, its assets and tag can no longer be changed. The release workflow published the release from semantic-release and only then let the `build` jobs attach archives with `gh release upload --clobber` (0004). With immutable releases those uploads fail, and the release stays public without binaries, with a tag that cannot be reused.

## Decision

- semantic-release's GitHub plugin creates the release as a draft (`draftRelease: true` in `release/.releaserc.json`). semantic-release still creates and pushes the tag.
- The `build` jobs upload their archives and `.sha256` files to the draft. `--clobber` stays, so a rerun of a failed leg replaces its assets.
- A final `publish` job runs only when every `build` leg succeeded. It checks that the release is still a draft and holds all eight expected assets, then publishes it with `gh release edit --draft=false --latest`. Only then does the release become immutable.
- The plugin's comment on released issues and pull requests no longer links the release, because at that point the link points to the unpublished draft.

This amends 0004, whose upload step and "a rerun fills in missing assets" consequence assumed a published, mutable release.

## Consequences

A published release always has its full set of assets and can no longer be changed. If a build leg fails, the draft stays private: rerun the failed jobs, and `publish` runs when they pass, or delete the draft and its tag by hand. Issues and pull requests are commented on when the draft is created, before the release is public. The publish step can be exercised only by a real release; a semantic-release dry run covers the rest.
