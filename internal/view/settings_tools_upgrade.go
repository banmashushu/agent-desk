package view

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/proc"
	"agent-desk/locales"
)

const (
	cliProbeTimeout       = 5 * time.Second
	cliLatestProbeTimeout = 4 * time.Second
)

var semverTokenRE = regexp.MustCompile(`\b(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?\b`)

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

func (m *Model) hasInstalledCLI() bool {
	for _, c := range m.cliBins() {
		if c.bin != "" {
			return true
		}
	}
	return false
}

// cliUpdateAvailable reports whether tool key has a verified remote version
// strictly newer than its installed local version.
func (m *Model) cliUpdateAvailable(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	installed := m.settings.toolVersions[key]
	latest := m.settings.toolLatest[key]
	if !hasNewerCLIVersion(installed, latest) {
		return "", false
	}
	if clean := extractSemver(latest); clean != "" {
		return clean, true
	}
	return strings.TrimSpace(latest), true
}

func (m *Model) upgradeableCLICount() int {
	n := 0
	for _, c := range m.cliBins() {
		if c.bin != "" {
			if _, ok := m.cliUpdateAvailable(c.key); ok {
				n++
			}
		}
	}
	return n
}

func (m *Model) hasUpgradeableCLI() bool {
	return m.upgradeableCLICount() > 0
}

func (m *Model) anyCLIUpgrading() bool {
	for _, busy := range m.settings.toolUpgrading {
		if busy {
			return true
		}
	}
	return false
}

// probeToolVersions asynchronously reads `--version` and checks remote latest
// versions for each configured agent CLI when the settings page opens.
func (m *Model) probeToolVersions() {
	m.probeToolVersionsWithNotify(false)
}

// checkCLIUpdates re-checks installed and remote versions for all installed
// CLIs and reports the result via a toast.
func (m *Model) checkCLIUpdates() {
	m.probeToolVersionsWithNotify(true)
}

func (m *Model) probeToolVersionsWithNotify(notify bool) {
	if m.post == nil && m.probeCLI == nil && m.probeCLILatest == nil {
		return
	}
	clis := m.cliBins()
	if m.settings.toolVersions == nil {
		m.settings.toolVersions = map[string]string{}
	}
	if m.settings.toolLatest == nil {
		m.settings.toolLatest = map[string]string{}
	}
	probe := m.probeCLI
	if probe == nil {
		probe = defaultProbeCLIVersion
	}
	probeLatest := m.probeCLILatest
	if probeLatest == nil && m.post != nil {
		probeLatest = defaultProbeCLILatest
	}
	apply := func(versions, latest map[string]string) {
		m.settings.toolChecking = false
		if m.settings.toolVersions == nil {
			m.settings.toolVersions = map[string]string{}
		}
		if m.settings.toolLatest == nil {
			m.settings.toolLatest = map[string]string{}
		}
		for k, v := range versions {
			m.settings.toolVersions[k] = v
		}
		for k, v := range latest {
			m.settings.toolLatest[k] = v
		}
		if notify {
			if n := m.upgradeableCLICount(); n > 0 {
				m.toast(feedback.ToastProps{Title: locales.ToolCheckedFound(strconv.Itoa(n)), Type: feedback.ToastInfo})
			} else {
				m.toast(feedback.ToastProps{Title: locales.ToolCheckedNone(), Type: feedback.ToastSuccess})
			}
		}
	}
	if m.post == nil {
		versions := map[string]string{}
		latest := map[string]string{}
		for _, c := range clis {
			if c.bin == "" {
				continue
			}
			if v := probe(context.Background(), c.bin); v != "" {
				versions[c.key] = v
			}
			if probeLatest != nil {
				if lv := probeLatest(context.Background(), c.key, c.bin); lv != "" {
					latest[c.key] = lv
				}
			}
		}
		apply(versions, latest)
		return
	}
	m.settings.toolChecking = true
	post := m.post
	m.background(func() {
		versions := map[string]string{}
		latest := map[string]string{}
		for _, c := range clis {
			if c.bin == "" {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), cliProbeTimeout)
			if v := probe(ctx, c.bin); v != "" {
				versions[c.key] = v
			}
			cancel()
			if probeLatest != nil {
				lctx, lcancel := context.WithTimeout(context.Background(), cliLatestProbeTimeout)
				if lv := probeLatest(lctx, c.key, c.bin); lv != "" {
					latest[c.key] = lv
				}
				lcancel()
			}
		}
		post(func() { apply(versions, latest) })
	})
}

func (m *Model) upgradeAllCLIs() {
	for _, c := range m.cliBins() {
		if c.bin == "" || m.settings.toolUpgrading[c.key] {
			continue
		}
		if _, ok := m.cliUpdateAvailable(c.key); ok {
			m.startCLIUpgrade(c.key, c.name, c.bin)
		}
	}
}

func (m *Model) cancelCLIUpgrade(key string) {
	if key == "" {
		return
	}
	if cancel := m.settings.toolUpgradeCancel[key]; cancel != nil {
		cancel()
	}
	delete(m.settings.toolUpgradeCancel, key)
	delete(m.settings.toolUpgrading, key)
	if m.settings.toolUpgradeSeq != nil {
		m.settings.toolUpgradeSeq[key]++
	}
	if m.settings.toolStatus != nil {
		delete(m.settings.toolStatus, key)
	}
}

func (m *Model) startCLIUpgrade(key, name, bin string) {
	if bin == "" || m.settings.toolUpgrading[key] {
		return
	}
	if m.settings.toolUpgrading == nil {
		m.settings.toolUpgrading = map[string]bool{}
	}
	if m.settings.toolUpgradeCancel == nil {
		m.settings.toolUpgradeCancel = map[string]context.CancelFunc{}
	}
	if m.settings.toolUpgradeSeq == nil {
		m.settings.toolUpgradeSeq = map[string]uint64{}
	}
	if m.settings.toolStatus == nil {
		m.settings.toolStatus = map[string]toolUpgradeStatus{}
	}
	if m.settings.toolVersions == nil {
		m.settings.toolVersions = map[string]string{}
	}
	m.settings.toolUpgradeSeq[key]++
	seq := m.settings.toolUpgradeSeq[key]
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
		if m.settings.toolUpgradeSeq[key] != seq {
			// Cancelled or superseded by a newer upgrade attempt.
			return
		}
		delete(m.settings.toolUpgradeCancel, key)
		delete(m.settings.toolUpgrading, key)
		if errors.Is(err, context.Canceled) {
			delete(m.settings.toolStatus, key)
			return
		}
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
		ctx, cancel := context.WithCancel(context.Background())
		m.settings.toolUpgradeCancel[key] = cancel
		_, err := upgrader(ctx, key, bin)
		after := ""
		if err == nil {
			after = probe(context.Background(), bin)
		}
		cancel()
		finish(after, err)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.settings.toolUpgradeCancel[key] = cancel
	post := m.post
	m.background(func() {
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

// defaultProbeCLILatest queries public npm registries for the latest published
// version of supported agent CLIs. Returns "" when no registry applies or on
// network failure so no false upgrade button is shown.
func defaultProbeCLILatest(ctx context.Context, key, _ string) string {
	var url string
	switch key {
	case "claude":
		url = "https://registry.npmjs.org/@anthropic-ai/claude-code/latest"
	case "codex":
		url = "https://registry.npmjs.org/@openai/codex/latest"
	default:
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: cliLatestProbeTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Version)
}

func extractSemver(raw string) string {
	m := semverTokenRE.FindString(raw)
	return strings.TrimSpace(m)
}

func parseSemverParts(raw string) (maj, min, pat int, pre string, ok bool) {
	m := semverTokenRE.FindStringSubmatch(raw)
	if len(m) < 4 {
		return 0, 0, 0, "", false
	}
	var err1, err2, err3 error
	maj, err1 = strconv.Atoi(m[1])
	min, err2 = strconv.Atoi(m[2])
	pat, err3 = strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, "", false
	}
	if len(m) > 4 {
		pre = m[4]
	}
	return maj, min, pat, pre, true
}

// hasNewerCLIVersion reports whether latest is strictly newer than installed.
// When either version cannot be parsed as semver, it returns false so unknown
// versions never show a blind Upgrade button.
func hasNewerCLIVersion(installed, latest string) bool {
	iMaj, iMin, iPat, iPre, okI := parseSemverParts(installed)
	lMaj, lMin, lPat, lPre, okL := parseSemverParts(latest)
	if !okI || !okL {
		return false
	}
	if lMaj != iMaj {
		return lMaj > iMaj
	}
	if lMin != iMin {
		return lMin > iMin
	}
	if lPat != iPat {
		return lPat > iPat
	}
	// Release beats pre-release of the same X.Y.Z.
	if iPre != "" && lPre == "" {
		return true
	}
	if iPre == "" && lPre != "" {
		return false
	}
	return lPre > iPre
}

// upgradeEnvAndPath enriches PATH with standard developer tool locations
// (Homebrew, /usr/local/bin, ~/.local/bin, and the target binary's directory)
// so upgrades invoked from a macOS .app bundle can find `brew`, `npm`, etc.
func upgradeEnvAndPath(baseEnv []string, bin string) ([]string, string) {
	curPath := ""
	for _, kv := range baseEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			curPath = v
			break
		}
	}
	enriched := proc.FallbackPath(curPath)
	if dir := filepath.Dir(strings.TrimSpace(bin)); dir != "" && dir != "." {
		present := false
		for _, d := range filepath.SplitList(enriched) {
			if d == dir {
				present = true
				break
			}
		}
		if !present {
			if enriched != "" {
				enriched = dir + string(os.PathListSeparator) + enriched
			} else {
				enriched = dir
			}
		}
	}
	return proc.WithPath(baseEnv, enriched), enriched
}

// defaultUpgradeCLI upgrades Claude Code, Codex CLI, or Antigravity CLI using
// its native `update` subcommand, or `brew upgrade --cask codex` directly for
// Homebrew Cask-managed Codex installations on macOS/Linux.
func defaultUpgradeCLI(ctx context.Context, key, bin string) (string, error) {
	return upgradeCLIWithRunner(ctx, key, bin, os.Environ(), runUpgradeCmdEnv)
}

func upgradeCLIWithRunner(
	ctx context.Context,
	key, bin string,
	baseEnv []string,
	run func(ctx context.Context, env []string, bin string, args ...string) (string, error),
) (string, error) {
	env, path := upgradeEnvAndPath(baseEnv, bin)
	// If Codex is installed via Homebrew Cask, invoke `brew upgrade --cask codex`
	// directly using the enriched PATH (macOS .app bundles omit /opt/homebrew/bin
	// from default PATH) and return brew's real outcome instead of masking errors.
	if key == "codex" && runtime.GOOS != "windows" && isHomebrewCask(bin, "codex") {
		if brew, err := proc.LookPath("brew", path); err == nil {
			return run(ctx, env, brew, "upgrade", "--cask", "codex")
		}
	}
	out, err := run(ctx, env, bin, "update")
	if err == nil || errors.Is(err, context.Canceled) {
		return out, err
	}
	if key == "codex" && runtime.GOOS != "windows" && strings.Contains(strings.ToLower(out), "brew") {
		if brew, berr := proc.LookPath("brew", path); berr == nil {
			return run(ctx, env, brew, "upgrade", "--cask", "codex")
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

func runUpgradeCmdEnv(ctx context.Context, env []string, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	proc.ConfigureContextGroup(cmd)
	cmd.WaitDelay = 500 * time.Millisecond
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	proc.KillGroup(cmd)
	if errors.Is(ctx.Err(), context.Canceled) {
		return strings.TrimSpace(buf.String()), context.Canceled
	}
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
