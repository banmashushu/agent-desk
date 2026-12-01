package main

import (
	_ "embed"
	"encoding/json"

	"agent-desk/internal/buildinfo"
)

//go:embed mygo.json
var embeddedManifest []byte

//go:embed CHANGELOG.md
var embeddedChangelog string

func init() {
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(embeddedManifest, &m) == nil && m.Version != "" {
		buildinfo.SetAppVersion(m.Version)
	}
	buildinfo.SetChangelog(embeddedChangelog)
}
