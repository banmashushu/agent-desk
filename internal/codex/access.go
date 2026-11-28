package codex

import (
	"bytes"
	"encoding/json"
	"path/filepath"

	"agent-desk/internal/agent"
)

// wireProfile is a permission profile: extra access beyond the sandbox.
// Decoding refuses fields it does not know, since access the user cannot
// see must not be granted.
type wireProfile struct {
	Network *struct {
		Enabled *bool `json:"enabled"`
	} `json:"network"`
	FileSystem *struct {
		Entries          []wireEntry `json:"entries"`
		Read             []string    `json:"read"`
		Write            []string    `json:"write"`
		GlobScanMaxDepth *int        `json:"globScanMaxDepth"`
	} `json:"fileSystem"`
}

type wireEntry struct {
	Access string `json:"access"`
	Path   struct {
		Type    string `json:"type"`
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
		Value   struct {
			Kind    string  `json:"kind"`
			Path    string  `json:"path"`
			Subpath *string `json:"subpath"`
		} `json:"value"`
	} `json:"path"`
}

var accessKinds = map[string]agent.AccessKind{
	"read": agent.AccessRead, "write": agent.AccessWrite, "deny": agent.AccessDeny,
}

// parseAccess lists the access a profile grants. It reports false when the
// profile holds something it cannot show.
func parseAccess(raw json.RawMessage) ([]agent.Access, bool) {
	if len(bytes.TrimSpace(raw)) == 0 || string(raw) == "null" {
		return nil, true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var p wireProfile
	if dec.Decode(&p) != nil {
		return nil, false
	}
	var out []agent.Access
	if p.Network != nil && p.Network.Enabled != nil && *p.Network.Enabled {
		out = append(out, agent.Access{Kind: agent.AccessNetwork})
	}
	if fs := p.FileSystem; fs != nil {
		for _, e := range fs.Entries {
			a, ok := e.toAccess()
			if !ok {
				return nil, false
			}
			out = append(out, a)
		}
		for _, path := range fs.Write {
			out = append(out, agent.Access{Kind: agent.AccessWrite, Path: path})
		}
		for _, path := range fs.Read {
			out = append(out, agent.Access{Kind: agent.AccessRead, Path: path})
		}
	}
	return out, true
}

func (e wireEntry) toAccess() (agent.Access, bool) {
	kind, ok := accessKinds[e.Access]
	if !ok {
		return agent.Access{}, false
	}
	var path string
	switch e.Path.Type {
	case "path":
		path = e.Path.Path
	case "glob_pattern":
		path = e.Path.Pattern
	case "special":
		path, ok = specialPath(e.Path.Value.Kind, e.Path.Value.Path, e.Path.Value.Subpath)
	default:
		ok = false
	}
	return agent.Access{Kind: kind, Path: path}, ok && path != ""
}

// specialPath names one of the places the sandbox knows by name.
func specialPath(kind, path string, subpath *string) (string, bool) {
	switch kind {
	case "root":
		return "/", true
	case "minimal":
		return "<system>", true
	case "tmpdir":
		return "$TMPDIR", true
	case "slash_tmp":
		return "/tmp", true
	case "project_roots":
		if subpath != nil && *subpath != "" {
			return "<project>/" + *subpath, true
		}
		return "<project>", true
	case "unknown":
		if subpath != nil && *subpath != "" {
			path = filepath.Join(path, *subpath)
		}
		return path, path != ""
	default:
		return "", false
	}
}
