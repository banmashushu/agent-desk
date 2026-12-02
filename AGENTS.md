# Agent Desk — Repository Rules & Release Workflow

## Release & Publishing Standard Flow
Whenever releasing a new version of Agent Desk, always use the automated tag-driven GitHub Actions Release pipeline:

1. **Verify before tagging**:
   - Run `go tool mygo vet .`
   - Run `CGO_ENABLED=0 go test -count=1 ./internal/view/...`
   - Run `go test -race -count=1 ./internal/agent/... ./internal/buildinfo/... ./internal/gitx/... ./internal/orchestrator/... ./internal/session/... ./internal/store/... ./internal/app/... .`
2. **Bump version, update `CHANGELOG.md`, commit, and tag**:
   - Run `./scripts/release.sh <patch|minor|major|X.Y.Z>` (updates `mygo.json`, `internal/buildinfo/buildinfo.go`, prepends `CHANGELOG.md`, commits `chore(release): vX.Y.Z`, and creates annotated tag `vX.Y.Z`).
   - Edit `CHANGELOG.md` first (or amend the release commit before pushing) if curated release highlights are desired.
3. **Push to trigger automatic GitHub Release CI**:
   - Run `git push origin main --tags` (or run `PUSH=1 ./scripts/release.sh <patch|minor|major>`).
   - Pushing any `v*.*.*` tag automatically triggers `.github/workflows/release.yml` on `macos-15`, which runs `go tool mygo build -platform darwin/arm64`, packages `.dmg`, `.zip`, and `SHA256SUMS.txt`, extracts release notes from `CHANGELOG.md`, and publishes the GitHub Release to `banmashushu/agent-desk`.
   - The in-app update checker (`internal/buildinfo/update.go`) automatically checks `banmashushu/agent-desk` GitHub Releases on startup and in **Settings → About Agent Desk**.

## Git & Licensing Conventions
- **License**: MIT License (`LICENSE`, `Copyright (c) 2026 banmashushu`).
- **Git identity**: This repository uses local identity `banmashushu <939588372@qq.com>` and SSH remote `origin = git@gh-personal:banmashushu/agent-desk.git`.

## Development & Localization Notes
- **Self-hosted development**: Never run `pkill -x agent-desk` when developing inside Agent Desk; run `go tool mygo build -skip-dmg` and let the running app offer its titlebar **New build · Restart** pill.
- **Locales**: After changing `locales/en.json` or `locales/zh-Hans.json`, run `go tool mygo generate` to refresh `locales/catalog_gen.go`.
