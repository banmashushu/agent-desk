# Agent Desk — Repository Rules & Release Workflow

## Release & Publishing Standard Flow
Whenever releasing a new version of Agent Desk, always use the automated tag-driven GitHub Actions Release pipeline:

1. **Verify before tagging**:
   - Run `go tool mygo vet .`
   - Run `CGO_ENABLED=0 go test -count=1 ./internal/view/...`
   - Run `go test -race -count=1 ./internal/agent/... ./internal/buildinfo/... ./internal/desktop/... ./internal/gitx/... ./internal/orchestrator/... ./internal/session/... ./internal/store/... ./internal/app/... .`
   - Verify cross-platform compilation: `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` and `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...`
2. **Bump version, update `CHANGELOG.md`, commit, and tag**:
   - Run `./scripts/release.sh <patch|minor|major|X.Y.Z>` (updates `mygo.json`, `internal/buildinfo/buildinfo.go`, prepends `CHANGELOG.md`, commits `chore(release): vX.Y.Z`, and creates annotated tag `vX.Y.Z`).
   - Edit `CHANGELOG.md` first (or amend the release commit before pushing) if curated release highlights are desired.
3. **Push to trigger automatic GitHub Release CI**:
   - Run `git push origin main --tags` (or run `PUSH=1 ./scripts/release.sh <patch|minor|major>`).
   - Pushing any `v*.*.*` tag automatically triggers `.github/workflows/release.yml` across `macos-15`, `ubuntu-latest`, and `windows-latest`, building macOS `.dmg`/`.zip`, Linux `.deb`/`.rpm`/`.tar.gz`, Windows `.exe` installer/`.zip`, and `SHA256SUMS.txt`, extracting release notes from `CHANGELOG.md`, and publishing the GitHub Release to `banmashushu/agent-desk`.
   - The in-app update checker (`internal/buildinfo/update.go`) automatically checks `banmashushu/agent-desk` GitHub Releases on startup and in **Settings → About Agent Desk**.

## Project Layout
- Repository root keeps a single minimal entry point: `main.go` (embeds `mygo.json` & `CHANGELOG.md` and calls `desktop.Run()`).
- Desktop application wiring lives in `internal/desktop/`; domain/engine packages live under `internal/`.

## Git & Licensing Conventions
- **License**: MIT License (`LICENSE`, `Copyright (c) 2026 banmashushu`).
- **Git identity**: This repository uses local identity `banmashushu <939588372@qq.com>` and SSH remote `origin = git@gh-personal:banmashushu/agent-desk.git`.

## Development & Localization Notes
- **Self-hosted development**: Never run `pkill -x agent-desk` when developing inside Agent Desk; run `./scripts/build-macos.sh` (or `go tool mygo build -skip-dmg` when no local signing cert is configured) and let the running app offer its titlebar **New build · Restart** pill.
- **macOS Fixed Code Signing (TCC Persistence)**:
  - Run `./scripts/setup-local-sign.sh` once to create and trust a local self-signed Code Signing certificate (`Agent Desk Local Sign`), so `./scripts/build-macos.sh` signs every rebuild with a fixed identity and preserves macOS Accessibility & Screen Recording permissions.
  - For GitHub Actions Release builds, configure repository Secrets `MACOS_SIGN_P12_BASE64` and `MACOS_SIGN_P12_PASSWORD` (works with both an Apple `Developer ID Application` `.p12` and the exported self-signed `.p12`; optional `MACOS_SIGN_IDENTITY`). To also enable Apple notarization on `Developer ID Application` builds, set `APPLE_ID`, `APPLE_APP_PASSWORD`, and `APPLE_TEAM_ID`.
- **Locales**: After changing `locales/en.json` or `locales/zh-Hans.json`, run `go tool mygo generate` to refresh `locales/catalog_gen.go`.
