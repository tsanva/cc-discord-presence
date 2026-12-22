---
name: release
description: Prepare and publish a new release of cc-discord-presence. Use when asked to release, tag, bump the version, or ship a stable or pre-release version.
---

# Release

Pushing `main` is what ships: users install and update the plugin from `main`, and its start scripts download exactly the version they name. So `main` moves last, once that version's binaries are public and known to work.

Get the version number from the user: `vX.X.X` for a stable release, or a `-dev`, `-alpha`, `-beta` or `-rc.N` suffix for a pre-release. Get their go-ahead before each step that others can see: pushing the tag, publishing the draft, and moving `main`.

## Steps

1. **Prepare on a branch**, rebased on current `main`. Update the changelog (below) and the version in all four places, run `go test ./...` (CI only runs on a tag), then open a PR and get it reviewed. All four must match the tag exactly, suffix included:
   - `scripts/start.sh` - `VERSION="vX.X.X"`
   - `scripts/start.ps1` - `$Version = "vX.X.X"`
   - `.claude-plugin/plugin.json` - `"version": "X.X.X"` (no 'v' prefix)
   - `.claude-plugin/marketplace.json` - `"version": "X.X.X"` (no 'v' prefix)

2. **Tag the PR's head commit** and push only the tag:
   ```bash
   git fetch origin && git merge-base --is-ancestor origin/main HEAD && git tag -a vX.X.X -m "vX.X.X" && git push origin vX.X.X
   ```
   The Release workflow (`.github/workflows/release.yml`) checks that all four versions match the tag, runs the tests, builds all binaries and creates a **draft** release, which users can't download from.

3. **Check the draft.** It must have all five binaries:
   - `cc-discord-presence-darwin-arm64`
   - `cc-discord-presence-darwin-amd64`
   - `cc-discord-presence-linux-amd64`
   - `cc-discord-presence-linux-arm64`
   - `cc-discord-presence-windows-amd64.exe`

   Download the one for this platform (`gh release download vX.X.X -p '<binary>'`), stop the installed daemon, and confirm that the new binary runs and shows the card. Then replace the generated notes (below): `gh release edit vX.X.X --notes-file notes.md`.

4. **Publish it:** `gh release edit vX.X.X --draft=false`. For a pre-release, add `--prerelease` and stop after step 5: pre-releases don't move `main`.

5. **Check that users can download it.** GitHub can return a 404 for a file for a minute or so after publishing, so this retries for up to two minutes per file:
   ```bash
   for p in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64 windows-amd64.exe; do
     curl -fsSL --retry 12 --retry-delay 10 --retry-all-errors -o /dev/null "https://github.com/tsanva/cc-discord-presence/releases/download/vX.X.X/cc-discord-presence-$p" && echo "ok $p" || echo "FAILED $p"
   done
   ```
   Go on only if all five say `ok`. Run step 6 as a separate command after reading this output, never chained to it.

6. **Fast-forward `main`** to the tagged commit (GitHub marks the PR merged):
   ```bash
   git push origin vX.X.X^{commit}:main
   ```
   If this is rejected, `main` moved after you tagged: rebase and release the next patch version. Don't force-push.

7. **Check the update as a user:** run `claude plugin marketplace update cc-discord-presence` and `claude plugin update cc-discord-presence@cc-discord-presence`, start a new session, and confirm that the new version downloads.

## If something goes wrong

- **Before step 4:** delete the draft and the tag, fix it and tag again.
- **From step 4 on:** never reuse the version. The start scripts compare version strings only, so anyone who already has that version would keep the bad binary. Release the next patch version instead.

## Changelog

- Add a section for the version under `## [Unreleased]`, with changes under `### Added`, `### Changed`, `### Fixed` and `### Removed`
- Add a `### Contributors` section listing contributors and what they contributed
- Update the comparison links at the bottom

## Release notes

Credit each contributor and link to the changelog:

```markdown
## What's New

[Summary of key changes]

### 👥 Contributors
- **Name** ([@username](https://github.com/username)) - What they contributed

**Full Changelog**: [CHANGELOG.md](https://github.com/tsanva/cc-discord-presence/blob/main/CHANGELOG.md)
```
