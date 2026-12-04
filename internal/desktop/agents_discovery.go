package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/antigravity"
	"agent-desk/internal/buildinfo"
	"agent-desk/internal/claude"
	"agent-desk/internal/cliagent"
	"agent-desk/internal/config"
	"agent-desk/internal/discovery"
)

const agentTestTimeout = 4 * time.Second

type agentDriverKey struct {
	protocol agent.Protocol
	binary   string
	args     string
	// permArgs are the permission arguments, as permissionArgsKey writes
	// them: a change in them makes a new driver too.
	permArgs string
}

// permissionArgsKey writes a CLI agent's permission arguments as one
// comparable string, in the order of the permissions.
func permissionArgsKey(in map[agent.Permission][]string) string {
	var b strings.Builder
	for _, p := range agent.Permissions("") {
		if args, ok := in[p]; ok {
			b.WriteString(string(p) + "=" + strings.Join(args, "\x00") + "\x01")
		}
	}
	return b.String()
}

func clonePermissionArgs(in map[agent.Permission][]string) map[agent.Permission][]string {
	if in == nil {
		return nil
	}
	out := make(map[agent.Permission][]string, len(in))
	for p, args := range in {
		out[p] = slices.Clone(args)
	}
	return out
}

// setCustomAgents attaches the ~/.agent-desk/agents.json store, applies any
// disabled state for built-in agents, and immediately registers saved custom
// agent display metadata so existing sessions render proper names and badges
// before background PATH discovery completes.
func (e *engine) setCustomAgents(store *config.CustomAgentsStore) {
	e.discoveryMu.Lock()
	e.customAgents = store
	e.discoveryMu.Unlock()
	if store == nil {
		return
	}
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		info := e.builtInInfo(p)
		agent.RegisterProviderInfo(info)
		if !info.Enabled && e.sessions != nil {
			e.sessions.UnregisterDriver(p)
		}
	}
	for _, ca := range store.List() {
		agent.RegisterProviderInfo(agent.ProviderInfo{
			ID:        ca.ID,
			Name:      ca.Name,
			Protocol:  ca.Protocol,
			Binary:    ca.Binary,
			Args:      slices.Clone(ca.Args),
			AccentHex: ca.AccentHex,
			Custom:    true,
			Enabled:   ca.Enabled && !store.IsDisabled(ca.ID),

			PermissionArgs: clonePermissionArgs(ca.PermissionArgs),
		})
	}
}

func (e *engine) isBuiltInEnabled(p agent.Provider) bool {
	e.discoveryMu.Lock()
	store := e.customAgents
	e.discoveryMu.Unlock()
	return store == nil || !store.IsDisabled(p)
}

func (e *engine) builtInBinary(p agent.Provider) string {
	switch p {
	case agent.Claude:
		return e.tools.Claude
	case agent.Codex:
		return e.tools.Codex
	case agent.Antigravity:
		return e.tools.Antigravity
	default:
		return ""
	}
}

func (e *engine) builtInInfo(p agent.Provider) agent.ProviderInfo {
	var proto agent.Protocol
	var name string
	switch p {
	case agent.Claude:
		proto, name = agent.ProtocolClaude, "Claude"
	case agent.Codex:
		proto, name = agent.ProtocolCodex, "Codex"
	case agent.Antigravity:
		proto, name = agent.ProtocolACP, "Antigravity"
	}
	return agent.ProviderInfo{
		ID:       p,
		Name:     name,
		Protocol: proto,
		Binary:   e.builtInBinary(p),
		BuiltIn:  true,
		Enabled:  e.isBuiltInEnabled(p),
		Caps:     agent.DefaultCapabilities(p, proto),
	}
}

// discoveredAgents returns a copy of all currently known auto-discovered and
// user-configured third-party AI agents.
func (e *engine) discoveredAgents() []agent.ProviderInfo {
	e.discoveryMu.Lock()
	defer e.discoveryMu.Unlock()
	return cloneProviderInfos(e.discovered)
}

// syncDiscoveredAgents scans PATH for installed AI agent CLIs, merges them with
// user-defined custom agents in ~/.agent-desk/agents.json, and hot-registers or
// unregisters their drivers on session.Manager with zero app restart.
func (e *engine) syncDiscoveredAgents(ctx context.Context) ([]agent.ProviderInfo, int) {
	e.discoveryMu.Lock()
	scanFn := e.scanAgents
	store := e.customAgents
	e.discoveryMu.Unlock()

	var autoFound []agent.ProviderInfo
	if scanFn != nil {
		autoFound = scanFn(ctx)
	} else {
		autoFound = discovery.Scan(ctx, discovery.Options{Env: e.env})
	}

	byID := make(map[agent.Provider]agent.ProviderInfo, len(autoFound))
	for _, info := range autoFound {
		if !info.ID.Valid() || info.ID.BuiltIn() {
			continue
		}
		if store != nil {
			info.Enabled = !store.IsDisabled(info.ID)
		}
		byID[info.ID] = info
	}

	if store != nil {
		for _, ca := range store.List() {
			if !ca.ID.Valid() || ca.ID.BuiltIn() {
				continue
			}
			prev, hadAuto := byID[ca.ID]
			resolved := discovery.ResolveExecutable(ca.Binary, e.env)
			binPath := ca.Binary
			if resolved != "" {
				binPath = resolved
			}
			proto := ca.Protocol
			args := slices.Clone(ca.Args)
			if proto == "" || proto == agent.ProtocolAuto {
				proto = agent.ProtocolAuto
				if resolved != "" {
					probedProto, probedArgs, err := discovery.ProbeBinary(ctx, resolved, e.env)
					if err == nil {
						proto = probedProto
						if len(args) == 0 {
							args = probedArgs
						}
					} else if e.logger != nil {
						// Left at auto, the agent gets no driver until a
						// later scan's probe answers.
						e.logger.Warn("custom agent: probing its protocol failed", "agent", ca.ID, "error", err)
					}
				}
			}
			if proto == agent.ProtocolCodex && e.logger != nil {
				e.logger.Warn("custom agent: the codex protocol is only for the built-in Codex agent; not starting it", "agent", ca.ID)
			}
			if proto == agent.ProtocolACP && args == nil {
				// Empty non-nil slice tells antigravity.StartServer to run the
				// binary directly without Antigravity's default "acp --stdio".
				args = []string{}
			}
			accent := ca.AccentHex
			if accent == "" {
				accent = prev.AccentHex
			}
			byID[ca.ID] = agent.ProviderInfo{
				ID:          ca.ID,
				Name:        ca.Name,
				Protocol:    proto,
				Binary:      binPath,
				Args:        args,
				AccentHex:   accent,
				AutoFound:   hadAuto,
				Custom:      true,
				Enabled:     ca.Enabled && !store.IsDisabled(ca.ID),
				InstallHint: prev.InstallHint,

				PermissionArgs: clonePermissionArgs(ca.PermissionArgs),
			}
		}
	}

	merged := make([]agent.ProviderInfo, 0, len(byID))
	for _, info := range byID {
		merged = append(merged, info)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].ID < merged[j].ID })

	return e.reconcileDiscoveredAgents(merged)
}

func (e *engine) reconcileDiscoveredAgents(merged []agent.ProviderInfo) ([]agent.ProviderInfo, int) {
	type regOp struct {
		id  agent.Provider
		drv agent.Driver
	}

	var (
		toRegister   []regOp
		toUnregister []agent.Provider
		toClose      []*antigravity.LazyACPDriver
		newlyAdded   int
	)

	e.discoveryMu.Lock()
	if e.lazyACP == nil {
		e.lazyACP = map[agent.Provider]*antigravity.LazyACPDriver{}
	}
	if e.activeSpec == nil {
		e.activeSpec = map[agent.Provider]agentDriverKey{}
	}
	prevIDs := make(map[agent.Provider]bool, len(e.discovered))
	for _, prev := range e.discovered {
		prevIDs[prev.ID] = true
	}
	nextIDs := make(map[agent.Provider]bool, len(merged))

	for i := range merged {
		info := agent.RegisterProviderInfo(merged[i])
		merged[i] = info
		nextIDs[info.ID] = true
		if !prevIDs[info.ID] {
			newlyAdded++
		}
		resolved := discovery.ResolveExecutable(info.Binary, e.env)
		// Only a protocol a driver here speaks runs: not one a probe has
		// yet to settle, nor Codex's app-server, which only the built-in
		// Codex agent is driven with.
		active := info.Enabled && resolved != "" && discovery.Drivable(info.Protocol)
		if active {
			spec := agentDriverKey{
				protocol: info.Protocol,
				binary:   resolved,
				args:     strings.Join(info.Args, "\x00"),
				permArgs: permissionArgsKey(info.PermissionArgs),
			}
			if cur, ok := e.activeSpec[info.ID]; !ok || cur != spec {
				if old, ok := e.lazyACP[info.ID]; ok {
					toClose = append(toClose, old)
					delete(e.lazyACP, info.ID)
				}
				effective := info
				effective.Binary = resolved
				drv, lazy := e.buildAgentDriver(effective)
				if lazy != nil {
					e.lazyACP[info.ID] = lazy
				}
				e.activeSpec[info.ID] = spec
				toRegister = append(toRegister, regOp{id: info.ID, drv: drv})
			}
		} else {
			if old, ok := e.lazyACP[info.ID]; ok {
				toClose = append(toClose, old)
				delete(e.lazyACP, info.ID)
			}
			if _, ok := e.activeSpec[info.ID]; ok {
				delete(e.activeSpec, info.ID)
				toUnregister = append(toUnregister, info.ID)
			}
		}
	}

	for id := range e.activeSpec {
		if !nextIDs[id] {
			if old, ok := e.lazyACP[id]; ok {
				toClose = append(toClose, old)
				delete(e.lazyACP, id)
			}
			delete(e.activeSpec, id)
			toUnregister = append(toUnregister, id)
		}
	}
	for id := range prevIDs {
		if !nextIDs[id] {
			agent.UnregisterProviderInfo(id)
		}
	}
	e.discovered = cloneProviderInfos(merged)
	e.discoveryMu.Unlock()

	for _, lazy := range toClose {
		lazy.Close()
	}
	if e.sessions != nil {
		for _, id := range toUnregister {
			e.sessions.UnregisterDriver(id)
		}
		for _, op := range toRegister {
			e.sessions.RegisterDriver(op.id, op.drv)
		}
	}
	if newlyAdded > 0 && e.logger != nil {
		e.logger.Info("auto-discovered external AI agents", "total", len(merged), "added", newlyAdded)
	}
	return cloneProviderInfos(merged), newlyAdded
}

func (e *engine) buildAgentDriver(info agent.ProviderInfo) (agent.Driver, *antigravity.LazyACPDriver) {
	switch info.Protocol {
	case agent.ProtocolACP:
		args := slices.Clone(info.Args)
		if args == nil {
			args = []string{}
		}
		home, _ := os.UserHomeDir()
		drv := antigravity.NewLazyACPDriver(antigravity.ServerOptions{
			Name:    info.Name,
			Path:    info.Binary,
			Args:    args,
			Env:     e.env,
			Dir:     home,
			Version: buildinfo.Current().Version,
			Client:  antigravity.Options{Logger: e.logger},
		})
		return drv, drv
	case agent.ProtocolClaude:
		return &claude.Driver{
			Path:   info.Binary,
			Env:    e.env,
			Logger: e.logger,
		}, nil
	default: // agent.ProtocolCLI: reconcileDiscoveredAgents starts no other
		return &cliagent.Driver{
			Name:           info.Name,
			Path:           info.Binary,
			Args:           slices.Clone(info.Args),
			PermissionArgs: clonePermissionArgs(info.PermissionArgs),
			Env:            e.env,
			Logger:         e.logger,
		}, nil
	}
}

func (e *engine) setAgentEnabled(ctx context.Context, id agent.Provider, enabled bool) ([]agent.ProviderInfo, error) {
	e.discoveryMu.Lock()
	store := e.customAgents
	cached := cloneProviderInfos(e.discovered)
	builtInDrv := e.builtInDrivers[id]
	e.discoveryMu.Unlock()

	if store == nil {
		return cached, errors.New("custom agent store unavailable")
	}
	if err := store.SetEnabled(id, enabled); err != nil {
		return cached, err
	}
	if id.BuiltIn() {
		info := e.builtInInfo(id)
		info.Enabled = enabled
		agent.RegisterProviderInfo(info)
		if e.sessions != nil {
			if enabled && builtInDrv != nil {
				e.sessions.RegisterDriver(id, builtInDrv)
				if id == agent.Codex && e.codexPath != "" && e.ctx != nil {
					go e.startCodex()
				}
				if id == agent.Antigravity && e.agyPath != "" && e.ctx != nil {
					go e.startAntigravity()
				}
			} else if !enabled {
				e.sessions.UnregisterDriver(id)
			}
		}
		return cached, nil
	}
	found := false
	for i := range cached {
		if cached[i].ID == id {
			cached[i].Enabled = enabled
			found = true
			break
		}
	}
	if found {
		list, _ := e.reconcileDiscoveredAgents(cached)
		return list, nil
	}
	list, _ := e.syncDiscoveredAgents(ctx)
	return list, nil
}

func (e *engine) saveCustomAgent(ctx context.Context, ca config.CustomAgent) ([]agent.ProviderInfo, error) {
	e.discoveryMu.Lock()
	store := e.customAgents
	e.discoveryMu.Unlock()
	if store == nil {
		return e.discoveredAgents(), errors.New("custom agent store unavailable")
	}
	if err := store.Upsert(ca); err != nil {
		return e.discoveredAgents(), err
	}
	list, _ := e.syncDiscoveredAgents(ctx)
	return list, nil
}

func (e *engine) deleteCustomAgent(ctx context.Context, id agent.Provider) ([]agent.ProviderInfo, error) {
	e.discoveryMu.Lock()
	store := e.customAgents
	e.discoveryMu.Unlock()
	if store == nil {
		return e.discoveredAgents(), errors.New("custom agent store unavailable")
	}
	if err := store.Delete(id); err != nil {
		return e.discoveredAgents(), err
	}
	list, _ := e.syncDiscoveredAgents(ctx)
	return list, nil
}

func (e *engine) testDiscoveredAgent(ctx context.Context, id agent.Provider) (string, error) {
	var info agent.ProviderInfo
	found := false
	for _, a := range e.discoveredAgents() {
		if a.ID == id {
			info = a
			found = true
			break
		}
	}
	if !found {
		if id.BuiltIn() {
			info = e.builtInInfo(id)
			found = true
		} else {
			var ok bool
			info, ok = agent.LookupProviderInfo(id)
			if !ok {
				return "", fmt.Errorf("agent %q not found", id)
			}
		}
	}
	bin := info.Binary
	if bin == "" && id.BuiltIn() {
		switch id {
		case agent.Claude:
			bin = "claude"
		case agent.Codex:
			bin = "codex"
		case agent.Antigravity:
			bin = "agy"
		}
	}
	resolved := discovery.ResolveExecutable(bin, e.env)
	if resolved == "" {
		return "", fmt.Errorf("executable %q not found on PATH", bin)
	}

	protoLabel := strings.ToUpper(string(info.Protocol))
	if protoLabel == "" {
		protoLabel = "CLI"
	}
	for _, flag := range []string{"--version", "-v"} {
		tctx, cancel := context.WithTimeout(ctx, agentTestTimeout)
		cmd := exec.CommandContext(tctx, resolved, flag)
		if len(e.env) > 0 {
			cmd.Env = e.env
		}
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil {
			if line := firstMeaningfulLine(string(out)); line != "" {
				return protoLabel + " · " + line, nil
			}
		}
	}
	return protoLabel + " · " + resolved, nil
}

func (e *engine) closeLazyACP() {
	e.discoveryMu.Lock()
	drivers := make([]*antigravity.LazyACPDriver, 0, len(e.lazyACP))
	for _, d := range e.lazyACP {
		drivers = append(drivers, d)
	}
	e.lazyACP = nil
	e.activeSpec = nil
	e.discoveryMu.Unlock()
	for _, d := range drivers {
		d.Close()
	}
}

func cloneProviderInfos(in []agent.ProviderInfo) []agent.ProviderInfo {
	out := make([]agent.ProviderInfo, len(in))
	for i, info := range in {
		info.Args = slices.Clone(info.Args)
		info.PermissionArgs = clonePermissionArgs(info.PermissionArgs)
		out[i] = info
	}
	return out
}

func firstMeaningfulLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > 64 {
			return line[:64] + "…"
		}
		return line
	}
	return ""
}
