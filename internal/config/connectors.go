package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"agent-desk/internal/store"
)

// ConnectorAuthMode describes how a curated connector authenticates after
// installation so the UI can launch OAuth directly, install in one click, or
// open the configuration form when custom connection details are required.
type ConnectorAuthMode string

const (
	ConnectorAuthOAuth ConnectorAuthMode = "oauth"
	ConnectorAuthNone  ConnectorAuthMode = "none"
	ConnectorAuthForm  ConnectorAuthMode = "form"
)

// ConnectorTemplate describes a curated developer connector that users can
// install into Claude Code, Codex CLI, and Antigravity CLI in one click.
type ConnectorTemplate struct {
	ID          string
	Name        string
	Category    string
	Description string
	AuthMode    ConnectorAuthMode
	Entry       MCPServerEntry
	EnvHints    []string // e.g. ["API_KEY"] when using manual token setup
}

// PopularConnectorTemplates returns a curated catalog of widely used developer
// connectors (GitHub, Atlassian, Linear, Notion, Sentry, Figma, Context7,
// Playwright, PostgreSQL, Memory). Remote OAuth-capable services use their
// official Streamable HTTP MCP endpoints so OAuth browser sign-in launches
// automatically without manual personal access tokens.
func PopularConnectorTemplates() []ConnectorTemplate {
	return []ConnectorTemplate{
		{
			ID:          "github",
			Name:        "GitHub",
			Category:    "Code & Git",
			Description: "Issues, PRs, code review, Actions & repository management (OAuth)",
			AuthMode:    ConnectorAuthOAuth,
			Entry: MCPServerEntry{
				Name: "github",
				URL:  "https://api.githubcopilot.com/mcp/",
			},
		},
		{
			ID:          "atlassian",
			Name:        "Atlassian (Jira & Confluence)",
			Category:    "Project",
			Description: "Query Jira issues, update tickets, and read/edit Confluence pages (OAuth)",
			AuthMode:    ConnectorAuthOAuth,
			Entry: MCPServerEntry{
				Name: "atlassian",
				URL:  "https://mcp.atlassian.com/v1/mcp",
			},
		},
		{
			ID:          "linear",
			Name:        "Linear",
			Category:    "Project",
			Description: "Track Linear issues, cycles, projects and roadmaps (OAuth)",
			AuthMode:    ConnectorAuthOAuth,
			Entry: MCPServerEntry{
				Name: "linear",
				URL:  "https://mcp.linear.app/mcp",
			},
		},
		{
			ID:          "notion",
			Name:        "Notion",
			Category:    "Docs",
			Description: "Search, read, and update Notion workspaces & design docs (OAuth)",
			AuthMode:    ConnectorAuthOAuth,
			Entry: MCPServerEntry{
				Name: "notion",
				URL:  "https://mcp.notion.com/mcp",
			},
		},
		{
			ID:          "sentry",
			Name:        "Sentry",
			Category:    "Observability",
			Description: "Inspect production stack traces, crash groups & error trends (OAuth)",
			AuthMode:    ConnectorAuthOAuth,
			Entry: MCPServerEntry{
				Name: "sentry",
				URL:  "https://mcp.sentry.dev/mcp",
			},
		},
		{
			ID:          "figma",
			Name:        "Figma",
			Category:    "Design",
			Description: "Read Figma frames, design tokens & component specs directly (OAuth)",
			AuthMode:    ConnectorAuthOAuth,
			Entry: MCPServerEntry{
				Name: "figma",
				URL:  "https://mcp.figma.com/mcp",
			},
		},
		{
			ID:          "context7",
			Name:        "Context7 Docs",
			Category:    "Docs",
			Description: "Up-to-date official library documentation & API references",
			AuthMode:    ConnectorAuthNone,
			Entry: MCPServerEntry{
				Name:    "context7",
				Command: "npx",
				Args:    []string{"-y", "@upstash/context7-mcp"},
			},
		},
		{
			ID:          "playwright",
			Name:        "Playwright Browser",
			Category:    "Browser",
			Description: "Headless/headed browser automation, DOM inspection & screenshots",
			AuthMode:    ConnectorAuthNone,
			Entry: MCPServerEntry{
				Name:    "playwright",
				Command: "npx",
				Args:    []string{"-y", "@playwright/mcp@latest"},
			},
		},
		{
			ID:          "memory",
			Name:        "Persistent Memory",
			Category:    "Knowledge",
			Description: "Local knowledge-graph memory shared across coding sessions",
			AuthMode:    ConnectorAuthNone,
			Entry: MCPServerEntry{
				Name:    "memory",
				Command: "npx",
				Args:    []string{"-y", "@modelcontextprotocol/server-memory"},
			},
		},
		{
			ID:          "postgres",
			Name:        "PostgreSQL",
			Category:    "Database",
			Description: "Inspect schemas and run read-only SQL queries against Postgres",
			AuthMode:    ConnectorAuthForm,
			Entry: MCPServerEntry{
				Name:    "postgres",
				Command: "npx",
				Args:    []string{"-y", "@modelcontextprotocol/server-postgres", "postgresql://localhost:5432/postgres"},
			},
		},
	}
}

// SetCodexAppEnabled updates [apps.<id>] enabled = true/false in Codex's
// config.toml while preserving all unrelated settings and comments.
func (s MCPStore) SetCodexAppEnabled(id string, enabled bool) error {
	id = strings.TrimSpace(id)
	if id == "" || s.CodexPath == "" {
		return errors.New("mcp: codex app id and config path required")
	}
	existing := ""
	if data, err := os.ReadFile(s.CodexPath); err == nil {
		existing = string(data)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	cleaned := removeCodexAppSection(existing, id)
	var b strings.Builder
	b.WriteString(strings.TrimRight(cleaned, "\n"))
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "[apps.%s]\nenabled = %t\n", formatTOMLKey(id), enabled)
	if err := os.MkdirAll(filepath.Dir(s.CodexPath), 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(s.CodexPath, []byte(b.String()))
}

func removeCodexAppSection(src, targetID string) string {
	lines := strings.Split(src, "\n")
	var out []string
	skipping := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(stripTOMLComment(raw))
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			header := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			skipping = parseCodexAppHeader(header) == targetID
		}
		if !skipping {
			out = append(out, raw)
		}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func parseCodexAppHeader(header string) string {
	const prefix = "apps."
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	rest := strings.Trim(strings.TrimSpace(header[len(prefix):]), "\"'")
	if rest == "" || strings.Contains(rest, ".") {
		return ""
	}
	return rest
}
