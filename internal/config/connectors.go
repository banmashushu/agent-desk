package config

import (
	"errors"
	"strconv"
	"strings"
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

// SetCodexAppEnabled sets enabled = true/false for [apps.<id>] in Codex's
// config.toml. Only that one value changes: default_tools_enabled, tool
// tables, comments and every other key stay exactly as they were.
func (s MCPStore) SetCodexAppEnabled(id string, enabled bool) error {
	id = strings.TrimSpace(id)
	if id == "" || s.CodexPath == "" {
		return errors.New("mcp: codex app id and config path required")
	}
	src, err := readOptionalFile(s.CodexPath)
	if err != nil {
		return err
	}
	if _, err := scanTOML(src); err != nil {
		return errCodexUnparseable
	}
	out, err := tomlSetValue(src, []string{"apps", id}, "enabled", strconv.FormatBool(enabled))
	if errors.Is(err, errTOMLInline) {
		return errors.New("mcp: this codex app is defined inline in config.toml; edit it by hand")
	}
	if err != nil {
		return err
	}
	return writeCodexConfig(s.CodexPath, out)
}
