package view

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/proc"
	"agent-desk/locales"
)

const (
	cliProbeTimeout   = 5 * time.Second
	cliUpgradeTimeout = 3 * time.Minute
)

type toolUpgradeStatus struct {
	ok  string
	err string
}

func effectiveToolBin(configured, inUse string) string {
	if s := strings.TrimSpace(configured); s != "" {
		return s
	}
	return strings.TrimSpace(inUse)
}

func (m *Model) cliBins() []struct {
	key  string
	name string
	bin  string
} {
	h := m.settings.hooks
	if h == nil {
		return nil
	}
	return []struct {
		key  string
		name string
		bin  string
	}{
		{"claude", "Claude", effectiveToolBin(m.settings.tools.Claude, h.InUse.Claude)},
		{"codex", "Codex", effectiveToolBin(m.settings.tools.Codex, h.InUse.Codex)},
		{"antigravity", "Antigravity (agy)", effectiveToolBin(m.settings.tools.Antigravity, h.InUse.Antigravity)},
	}
}

func (m *Model) hasUpgradeableCLI() bool {
	for _, c := range m.cliBins() {
		if c.bin != "" {
			return true
		}
	}
	return false
}

func (m *Model) anyCLIUpgrading() bool {
	for _, busy := range m.settings.toolUpgrading {
		if busy {
			return true
		}
	}
	return false
}

// probeToolVersions asynchronously reads `--version` for each configured agent
// CLI when the settings page opens.
func (m *Model) probeToolVersions() {
	if m.post == nil && m.probeCLI == nil {
		return
	}
	clis := m.cliBins()
	if m.settings.toolVersions == nil {
		m.settings.toolVersions = map[string]string{}
	}
	probe := m.probeCLI
	if probe == nil {
		probe = defaultProbeCLIVersion
	}
	if m.post == nil {
		for _, c := range clis {
			if c.bin != "" {
				if v := probe(context.Background(), c.bin); v != "" {
					m.settings.toolVersions[c.key] = v
				}
			}
		}
		return
	}
	post := m.post
	m.background(func() {
		results := map[string]string{}
		for _, c := range clis {
			if c.bin == "" {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), cliProbeTimeout)
			if v := probe(ctx, c.bin); v != "" {
				results[c.key] = v
			}
			cancel()
		}
		if len(results) == 0 {
			return
		}
		post(func() {
			if m.settings.toolVersions == nil {
				m.settings.toolVersions = map[string]string{}
			}
			for k, v := range results {
				m.settings.toolVersions[k] = v
			}
		})
	})
}

func (m *Model) upgradeAllCLIs() {
	for _, c := range m.cliBins() {
		if c.bin != "" && !m.settings.toolUpgrading[c.key] {
			m.startCLIUpgrade(c.key, c.name, c.bin)
		}
	}
}

func (m *Model) startCLIUpgrade(key, name, bin string) {
	if bin == "" {
		return
	}
	if m.settings.toolUpgrading == nil {
		m.settings.toolUpgrading = map[string]bool{}
	}
	if m.settings.toolStatus == nil {
		m.settings.toolStatus = map[string]toolUpgradeStatus{}
	}
	if m.settings.toolVersions == nil {
		m.settings.toolVersions = map[string]string{}
	}
	m.settings.toolUpgrading[key] = true
	m.settings.toolStatus[key] = toolUpgradeStatus{}
	before := m.settings.toolVersions[key]

	upgrader := m.upgradeCLI
	if upgrader == nil {
		upgrader = defaultUpgradeCLI
	}
	probe := m.probeCLI
	if probe == nil {
		probe = defaultProbeCLIVersion
	}

	finish := func(afterVer string, err error) {
		delete(m.settings.toolUpgrading, key)
		if err != nil {
			msg := locales.ToolUpgradeFailed(name, err.Error())
			m.settings.toolStatus[key] = toolUpgradeStatus{err: msg}
			m.toast(feedback.ToastProps{Title: msg, Type: feedback.ToastError})
			return
		}
		if afterVer != "" {
			m.settings.toolVersions[key] = afterVer
		}
		shown := afterVer
		if shown == "" {
			shown = before
		}
		var msg string
		if before != "" && afterVer != "" && before == afterVer {
			msg = locales.ToolUpgradeUpToDate(name, shown)
		} else {
			if before != "" && afterVer != "" && before != afterVer {
				shown = before + " → " + afterVer
			}
			msg = locales.ToolUpgradeDone(name, shown)
		}
		m.settings.toolStatus[key] = toolUpgradeStatus{ok: msg}
		m.toast(feedback.ToastProps{Title: msg, Type: feedback.ToastSuccess})
	}

	if m.post == nil {
		_, err := upgrader(context.Background(), key, bin)
		after := ""
		if err == nil {
			after = probe(context.Background(), bin)
		}
		finish(after, err)
		return
	}

	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), cliUpgradeTimeout)
		defer cancel()
		_, err := upgrader(ctx, key, bin)
		after := ""
		if err == nil {
			pctx, pcancel := context.WithTimeout(context.Background(), cliProbeTimeout)
			after = probe(pctx, bin)
			pcancel()
		}
		post(func() { finish(after, err) })
	})
}

func defaultProbeCLIVersion(ctx context.Context, bin string) string {
	out, err := proc.Output(ctx, proc.Spec{Path: bin, Args: []string{"--version"}})
	if err != nil && len(out) == 0 {
		return ""
	}
	for _, ln := range strings.Split(string(out), "\n") {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			return ln
		}
	}
	return ""
}

// defaultUpgradeCLI upgrades Claude Code, Codex CLI, or Antigravity CLI using
// its native `update` subcommand, with Homebrew Cask fallback for Homebrew-
// managed Codex installations on macOS/Linux.
func defaultUpgradeCLI(ctx context.Context, key, bin string) (string, error) {
	// If Codex is installed via Homebrew Cask, `brew upgrade --cask codex` is
	// the cleanest upgrade path; otherwise use `<bin> update`.
	if key == "codex" && runtime.GOOS != "windows" && isHomebrewCask(bin, "codex") {
		if brew, err := exec.LookPath("brew"); err == nil {
			out, err := runUpgradeCmd(ctx, brew, "upgrade", "--cask", "codex")
			if err == nil {
				return out, nil
			}
		}
	}
	out, err := runUpgradeCmd(ctx, bin, "update")
	if err == nil {
		return out, nil
	}
	if key == "codex" && runtime.GOOS != "windows" && strings.Contains(strings.ToLower(out), "brew") {
		if brew, berr := exec.LookPath("brew"); berr == nil {
			return runUpgradeCmd(ctx, brew, "upgrade", "--cask", "codex")
		}
	}
	return out, err
}

func isHomebrewCask(bin, cask string) bool {
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		real = bin
	}
	lower := strings.ToLower(filepath.ToSlash(real))
	return strings.Contains(lower, "/caskroom/"+strings.ToLower(cask)+"/")
}

func runUpgradeCmd(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = os.Environ()
	proc.ConfigureContextGroup(cmd)
	cmd.WaitDelay = 500 * time.Millisecond
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	proc.KillGroup(cmd)
	text := strings.TrimSpace(buf.String())
	if err != nil {
		summary := lastNonEmptyLine(text)
		if summary == "" {
			summary = err.Error()
		}
		return text, fmt.Errorf("%s", summary)
	}
	return text, nil
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if ln := strings.TrimSpace(lines[i]); ln != "" {
			if r := []rune(ln); len(r) > 140 {
				return string(r[:140]) + "…"
			}
			return ln
		}
	}
	return ""
}
