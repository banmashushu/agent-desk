package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/quota"
)

// CoreProxy wraps a local app.Core while transparently proxying live session
// execution and sequenced snapshot updates through an independent Agent Host
// Daemon so UI restarts never interrupt running agent turns.
type CoreProxy struct {
	app.Core
	client *Client

	mu        sync.RWMutex
	sessions  []agent.Snapshot
	providers []agent.Provider
	quotas    []quota.Snapshot
	lastSeq   uint64
	subs      map[int]func()
	nextSub   int

	cancel context.CancelFunc
	done   chan struct{}
}

// NewCoreProxy connects to an already-running daemon in dir, performs an
// initial snapshot sync, and starts a background auto-reconnecting event loop.
func NewCoreProxy(base app.Core, dir string) (*CoreProxy, error) {
	cli := NewClient(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := cli.Ping(ctx); err != nil {
		return nil, err
	}
	snaps, err := cli.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	provs, _ := cli.Providers(ctx)
	quots, _ := cli.Quotas(ctx)

	runCtx, runCancel := context.WithCancel(context.Background())
	p := &CoreProxy{
		Core:      base,
		client:    cli,
		sessions:  snaps,
		providers: provs,
		quotas:    quots,
		subs:      map[int]func(){},
		cancel:    runCancel,
		done:      make(chan struct{}),
	}
	go p.watchLoop(runCtx)
	return p, nil
}

// Close stops the proxy's background daemon subscription loop (leaving the
// daemon itself running so active sessions continue uninterrupted).
func (p *CoreProxy) Close() {
	if p == nil || p.cancel == nil {
		return
	}
	p.cancel()
	<-p.done
}

func (p *CoreProxy) watchLoop(ctx context.Context) {
	defer close(p.done)
	for {
		if ctx.Err() != nil {
			return
		}
		p.mu.RLock()
		seq := p.lastSeq
		p.mu.RUnlock()

		_ = p.client.Subscribe(ctx, seq, func(ev Event) {
			p.mu.Lock()
			if ev.Seq > 0 && ev.Seq < p.lastSeq {
				p.mu.Unlock()
				return
			}
			if ev.Seq > p.lastSeq {
				p.lastSeq = ev.Seq
			}
			p.mu.Unlock()
			if ev.Kind == "sessions" && len(ev.Payload) > 0 {
				var snaps []agent.Snapshot
				if json.Unmarshal(ev.Payload, &snaps) == nil {
					p.mu.Lock()
					p.sessions = snaps
					p.mu.Unlock()
					p.notify()
				}
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (p *CoreProxy) notify() {
	p.mu.RLock()
	fns := make([]func(), 0, len(p.subs))
	for _, fn := range p.subs {
		fns = append(fns, fn)
	}
	p.mu.RUnlock()
	for _, fn := range fns {
		fn()
	}
}

func (p *CoreProxy) Sessions() []agent.Snapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return slices.Clone(p.sessions)
}

func (p *CoreProxy) Providers() []agent.Provider {
	p.mu.RLock()
	provs := slices.Clone(p.providers)
	p.mu.RUnlock()
	if len(provs) > 0 {
		return provs
	}
	if p.Core != nil {
		return p.Core.Providers()
	}
	return nil
}

func (p *CoreProxy) Quotas() []quota.Snapshot {
	p.mu.RLock()
	q := slices.Clone(p.quotas)
	p.mu.RUnlock()
	if len(q) > 0 {
		return q
	}
	if p.Core != nil {
		return p.Core.Quotas()
	}
	return nil
}

func (p *CoreProxy) NewSession(req app.NewSessionRequest) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := p.client.CreateSession(ctx, req)
	if err == nil {
		p.refreshNow()
	}
	return id, err
}

func (p *CoreProxy) Send(sessionID, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := p.client.Send(ctx, sessionID, text)
	if err == nil {
		p.refreshNow()
	}
	return err
}

func (p *CoreProxy) Interrupt(sessionID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.client.Interrupt(ctx, sessionID)
	if err == nil {
		p.refreshNow()
	}
	return err
}

func (p *CoreProxy) Respond(sessionID, approvalID string, d agent.Decision) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.client.Respond(ctx, sessionID, approvalID, d)
	if err == nil {
		p.refreshNow()
	}
	return err
}

func (p *CoreProxy) Subscribe(fn func()) func() {
	p.mu.Lock()
	p.nextSub++
	id := p.nextSub
	p.subs[id] = fn
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.subs, id)
		p.mu.Unlock()
	}
}

func (p *CoreProxy) refreshNow() {
	p.mu.RLock()
	seqBefore := p.lastSeq
	p.mu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if snaps, err := p.client.Sessions(ctx); err == nil {
		p.mu.Lock()
		if p.lastSeq != seqBefore {
			p.mu.Unlock()
			return
		}
		p.sessions = snaps
		p.mu.Unlock()
		p.notify()
	}
}
