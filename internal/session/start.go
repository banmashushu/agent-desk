package session

import (
	"context"
	"errors"
	"strings"

	"agent-desk/internal/agent"
)

// beginStart starts or resumes the agent's session in the background, so
// the session can still be stopped while it starts.
func (a *actor) beginStart(ctx context.Context) {
	a.gen++
	gen := a.gen
	var env []string
	if a.meta.EnvText != "" {
		env = strings.Split(a.meta.EnvText, "\n")
	}
	opts := agent.StartOptions{
		Cwd: a.meta.Cwd, Model: a.meta.ModelChoice, Effort: a.meta.Effort, ServiceTier: a.meta.ServiceTier, Permission: a.meta.Permission, Env: env,
		OnEvent: func(e agent.Event) { a.inbox.push(event{gen: gen, e: e}) },
	}
	provider, providerID, forkFrom := a.meta.Provider, a.meta.ProviderID, a.meta.ForkFrom
	opts.MCP = a.issueMCP()
	a.startedModel, a.startedPermission, a.startedServiceTier = a.choice(), a.meta.Permission, a.meta.ServiceTier
	drv := a.m.opts.Drivers[provider]
	sctx, cancel := context.WithTimeout(ctx, startTimeout)
	a.cancelStart = cancel
	go func() {
		var (
			s   agent.Session
			err error
		)
		switch {
		case drv == nil:
			err = errors.New("session: no driver for " + string(provider))
		case providerID != "":
			s, err = drv.Resume(sctx, providerID, opts)
		case forkFrom != "":
			if forker, ok := drv.(agent.Forker); ok {
				s, err = forker.Fork(sctx, forkFrom, opts)
			} else {
				s, err = drv.Start(sctx, opts)
			}
		default:
			s, err = drv.Start(sctx, opts)
		}
		if !a.inbox.push(startResult{gen: gen, sess: s, err: err}) && s != nil {
			_ = s.Close() // the session closed while its agent started
		}
	}()
}

// onStarted takes the started session and hands it the waiting messages.
func (a *actor) onStarted(ctx context.Context, r startResult) {
	if r.gen != a.gen {
		// Stopped while starting: nothing may run in that session.
		if r.sess != nil {
			_ = r.sess.Close()
		}
		return
	}
	a.cancelStart()
	a.cancelStart = nil
	waiting := a.queued
	a.queued = nil
	wantCompact := a.pendingCompact
	a.pendingCompact = false
	if r.err != nil {
		a.releaseMCP()
		a.fail(ctx, "start", r.err)
		return
	}
	a.sess = r.sess
	a.staleStart = false // started with the permission of its start
	if a.startedModel != a.choice() {
		a.switchModel(ctx, a.startedModel) // chosen while the agent started
	}
	if a.startedPermission != a.meta.Permission {
		a.switchPermission(ctx) // chosen while the agent started
	}
	if a.startedServiceTier != a.meta.ServiceTier {
		a.switchServiceTier(ctx) // chosen while the agent started
	}
	if wantCompact {
		if c, ok := a.sess.(agent.Compacter); ok {
			a.runCompact(ctx, c)
		}
	}
	running := false
	for _, out := range waiting {
		if a.sess == nil {
			return
		}
		if running && a.queuesWhileBusy() {
			a.pendingQueue = append(a.pendingQueue, queuedEntry{id: "q-" + newID(), out: out})
			continue
		}
		running = a.deliver(ctx, out, running) || running
	}
}

// switchServiceTier asks the started agent for the chosen speed tier.
func (a *actor) switchServiceTier(ctx context.Context) {
	sw, ok := a.sess.(agent.ServiceTierSwitcher)
	if !ok {
		return
	}
	if err := sw.SetServiceTier(ctx, a.meta.ServiceTier); err != nil {
		a.m.opts.Logger.Warn("session: switching the speed tier failed", "session", a.id, "error", err)
		return
	}
	a.startedServiceTier = a.meta.ServiceTier
}

// stopStart abandons a starting session and the messages waiting for it.
func (a *actor) stopStart() {
	if a.cancelStart == nil {
		return
	}
	a.cancelStart()
	a.cancelStart = nil
	a.queued = nil
	a.pendingCompact = false
	a.gen++
	a.releaseMCP()
}

// issueMCP gives the agent being started its own access to the MCP server.
func (a *actor) issueMCP() *agent.MCPServer {
	a.releaseMCP()
	if a.m.opts.MCP == nil {
		return nil
	}
	srv, revoke := a.m.opts.MCP(a.id)
	a.revokeMCP = revoke
	return srv
}

// releaseMCP ends the access of an agent that went away.
func (a *actor) releaseMCP() {
	if a.revokeMCP != nil {
		a.revokeMCP()
		a.revokeMCP = nil
	}
}
