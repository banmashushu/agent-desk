// agent-desk is a multi-agent desktop workbench for Claude Code, Codex, and
// Antigravity.
package main

import (
	_ "embed"
	"encoding/json"
	"os"

	"agent-desk/internal/buildinfo"
	"agent-desk/internal/desktop"
)

//go:embed mygo.json
var embeddedManifest []byte

//go:embed CHANGELOG.md
var embeddedChangelog string

func main() {
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(embeddedManifest, &m) == nil && m.Version != "" {
		buildinfo.SetAppVersion(m.Version)
	}
	buildinfo.SetChangelog(embeddedChangelog)
	if code, handled := desktop.RunCLI(os.Args[1:]); handled {
		os.Exit(code)
	}
	desktop.Run()
}
