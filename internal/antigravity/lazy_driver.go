package antigravity

import (
	"context"
	"errors"
	"strings"
	"sync"

	"agent-desk/internal/agent"
)

// LazyACPDriver wraps Driver so any auto-discovered or custom ACP binary
// (e.g. opencode, gemini, goose, kimi, qwen, zcode-acp-server) starts its ACP
// server lazily on first session start instead of consuming memory while idle.
type LazyACPDriver struct {
	*Driver
	opts ServerOptions

	mu     sync.Mutex
	server *Server
	closed bool
}

var (
	_ agent.Driver        = (*LazyACPDriver)(nil)
	_ agent.ModelLister   = (*LazyACPDriver)(nil)
	_ agent.SkillLister   = (*LazyACPDriver)(nil)
	_ agent.SessionLister = (*LazyACPDriver)(nil)
)

// NewLazyACPDriver creates a lazy-starting ACP driver for opts.
func NewLazyACPDriver(opts ServerOptions) *LazyACPDriver {
	isAntigravity := strings.EqualFold(strings.TrimSpace(opts.Name), "antigravity")
	if !isAntigravity && strings.TrimSpace(opts.Client.Source) == "" {
		if src := strings.ToLower(strings.TrimSpace(opts.Name)); src != "" {
			opts.Client.Source = src
		} else {
			opts.Client.Source = "acp"
		}
	}
	d := &LazyACPDriver{opts: opts}
	d.Driver = NewDriver(d.ensureClient)
	d.Driver.generic = !isAntigravity
	return d
}

// runningClient returns the live ACP client if the server is already running,
// or nil without spawning a new process.
func (d *LazyACPDriver) runningClient() *Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.server == nil {
		return nil
	}
	select {
	case <-d.server.Done():
		return nil
	default:
		return d.server.Client()
	}
}

// ListExternal lists external sessions only when the lazy ACP server is already
// running, avoiding eager process spawns before any session starts.
func (d *LazyACPDriver) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	c := d.runningClient()
	if c == nil {
		return nil, nil
	}
	return c.ListExternal(ctx)
}

// Skills returns discovered skills only after the lazy ACP server has been
// started, avoiding eager process spawns while idle.
func (d *LazyACPDriver) Skills(_ context.Context, cwd string) ([]agent.Skill, error) {
	c := d.runningClient()
	if c == nil {
		return nil, nil
	}
	return d.Driver.skillsForClient(c, cwd), nil
}

// Models returns cached models or queries the server only if it is already
// running, avoiding eager process spawns before any session starts.
func (d *LazyACPDriver) Models(ctx context.Context) ([]agent.Model, error) {
	if cached := d.Driver.cachedModels(); len(cached) > 0 {
		return cached, nil
	}
	if d.runningClient() == nil {
		return nil, nil
	}
	return d.Driver.Models(ctx)
}

func (d *LazyACPDriver) ensureClient(ctx context.Context) (*Client, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, errors.New("acp: driver closed")
	}
	var dead *Server
	if d.server != nil {
		select {
		case <-d.server.Done():
			dead = d.server
			d.server = nil
		default:
			c := d.server.Client()
			d.mu.Unlock()
			return c, nil
		}
	}
	opts := d.opts
	d.mu.Unlock()
	if dead != nil {
		dead.Stop()
	}

	srv, err := StartServer(ctx, opts)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		srv.Stop()
		return nil, errors.New("acp: driver closed")
	}
	var replaced *Server
	if d.server != nil {
		select {
		case <-d.server.Done():
			replaced = d.server
			d.server = srv
		default:
			existing := d.server.Client()
			d.mu.Unlock()
			srv.Stop()
			return existing, nil
		}
	} else {
		d.server = srv
	}
	c := d.server.Client()
	d.mu.Unlock()
	if replaced != nil {
		replaced.Stop()
	}
	return c, nil
}

// Close stops the underlying ACP server if it was started.
func (d *LazyACPDriver) Close() {
	d.mu.Lock()
	d.closed = true
	srv := d.server
	d.server = nil
	d.mu.Unlock()
	if srv != nil {
		srv.Stop()
	}
}
