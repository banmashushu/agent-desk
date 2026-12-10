package antigravity

import (
	"context"
	"errors"
	"sync"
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

// NewLazyACPDriver creates a lazy-starting ACP driver for opts.
func NewLazyACPDriver(opts ServerOptions) *LazyACPDriver {
	d := &LazyACPDriver{opts: opts}
	d.Driver = NewDriver(d.ensureClient)
	return d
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
