// Package cliagent provides a universal streaming prompt-per-turn agent.Driver
// for AI coding CLIs that do not expose ACP, Codex app-server, or Claude
// stream-json (such as headless `--prompt` CLIs like zcode or custom scripts).
package cliagent

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agent-desk/internal/agent"
	"agent-desk/internal/proc"
)

const (
	stopGrace       = 2 * time.Second
	maxHistoryTurns = 6
	maxHistoryChars = 4000
)

// Driver starts universal CLI coding sessions in the session's workspace.
type Driver struct {
	Name string
	Path string
	Args []string
	// PermissionArgs are the extra arguments, put before Args, that hold
	// the CLI to each permission it can work in. A CLI has no way to ask
	// the user, nor does Agent Desk see what it does, so it is started only
	// in these permissions; nil means PermissionAuto alone, with no extra
	// arguments: it runs unattended.
	PermissionArgs map[agent.Permission][]string
	Env            []string
	Logger         *slog.Logger
}

var _ agent.Driver = (*Driver)(nil)

func (d *Driver) Start(_ context.Context, opts agent.StartOptions) (agent.Session, error) {
	if d.Path == "" {
		return nil, fmt.Errorf("%s: no path to executable", d.label())
	}
	permArgs, err := d.argsFor(opts)
	if err != nil {
		return nil, err
	}
	s := d.newSession(randomID(), opts, permArgs)
	s.emit(agent.SessionStarted{ProviderID: s.id})
	return s, nil
}

func (d *Driver) Resume(_ context.Context, providerID string, opts agent.StartOptions) (agent.Session, error) {
	if d.Path == "" {
		return nil, fmt.Errorf("%s: no path to executable", d.label())
	}
	permArgs, err := d.argsFor(opts)
	if err != nil {
		return nil, err
	}
	if providerID == "" {
		providerID = randomID()
	}
	s := d.newSession(providerID, opts, permArgs)
	s.emit(agent.SessionStarted{ProviderID: s.id})
	return s, nil
}

func (d *Driver) label() string {
	if d.Name != "" {
		return d.Name
	}
	return "cliagent"
}

// Permissions are the permissions the CLI can be held to, most careful
// first.
func (d *Driver) Permissions() []agent.Permission {
	return agent.CLIPermissions(d.PermissionArgs)
}

// argsFor is the extra arguments for the mode opts asks for, or an error
// when the CLI cannot be held to it: it never runs more freely than asked.
// No permission at all (a caller that does not choose) adds none.
func (d *Driver) argsFor(opts agent.StartOptions) ([]string, error) {
	want := opts.Permission
	if opts.PlanMode {
		want = agent.PermissionPlan
	}
	if want == "" {
		return nil, nil
	}
	offered := d.Permissions()
	if !slices.Contains(offered, want) {
		names := make([]string, len(offered))
		for i, p := range offered {
			names[i] = string(p)
		}
		return nil, fmt.Errorf("%w: %s runs prompt by prompt with no way to ask for approval or stay read-only, so it cannot work in %q mode; choose %s",
			agent.ErrPermissionUnsupported, d.label(), want, strings.Join(names, " or "))
	}
	return slices.Clone(d.PermissionArgs[want]), nil
}

func (d *Driver) newSession(id string, opts agent.StartOptions, permArgs []string) *cliSession {
	env := make([]string, 0, len(d.Env)+len(opts.Env))
	env = append(env, d.Env...)
	env = append(env, opts.Env...)
	return &cliSession{
		id:       id,
		driver:   d,
		cwd:      opts.Cwd,
		env:      env,
		args:     append(permArgs, d.Args...),
		onEvent:  opts.OnEvent,
		instance: randomID(),
	}
}

type turnRecord struct {
	user  string
	reply string
}

type cliSession struct {
	id     string
	driver *Driver
	cwd    string
	env    []string
	// args are the launch arguments: the permission's, then the driver's.
	args    []string
	onEvent func(agent.Event)
	// instance tells this process's turns from those of an earlier start
	// of the same conversation, whose items the transcript already holds.
	instance string

	mu          sync.Mutex
	closed      bool
	running     *proc.Process
	interrupted bool
	turnSeq     int
	history     []turnRecord
}

var _ agent.Session = (*cliSession)(nil)

func (s *cliSession) Send(_ context.Context, text string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return agent.ErrClosed
	}
	if s.running != nil {
		s.mu.Unlock()
		return errors.New("cliagent: a turn is already running")
	}
	s.turnSeq++
	turnID := fmt.Sprintf("turn-%s-%d", s.instance, s.turnSeq)
	itemID := fmt.Sprintf("agent-%s-%d", s.instance, s.turnSeq)
	prompt := s.buildPrompt(text)
	args := buildCommandArgs(s.args, prompt)
	s.interrupted = false

	p, err := proc.Start(proc.Spec{
		Path: s.driver.Path,
		Args: args,
		Dir:  s.cwd,
		Env:  s.env,
	})
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("%s: start failed: %w", s.driver.label(), err)
	}
	// Close stdin right away so non-interactive CLIs never block waiting for EOF.
	_ = p.Stdio().Close()
	s.running = p
	s.mu.Unlock()

	go s.streamTurn(p, turnID, itemID, text)
	return nil
}

func (s *cliSession) streamTurn(p *proc.Process, turnID, itemID, userText string) {
	s.emit(agent.TurnStarted{TurnID: turnID})
	s.emit(agent.ItemStarted{Item: agent.Item{ID: itemID, Kind: agent.ItemAgent}})

	var buf strings.Builder
	reader := bufio.NewReaderSize(p.Stdio(), 64*1024)
	firstLine := true
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			if !firstLine {
				line = "\n" + line
			}
			firstLine = false
			buf.WriteString(line)
			s.emit(agent.ItemDelta{ID: itemID, Delta: line})
		}
		if err != nil {
			break
		}
	}
	_, _ = io.Copy(io.Discard, reader)

	<-p.Done()
	exitErr := p.Err()
	stderrTail := strings.TrimSpace(p.StderrTail())
	p.Stop(stopGrace)

	s.mu.Lock()
	wasInterrupted := s.interrupted
	s.running = nil
	reply := strings.TrimSpace(buf.String())
	if !wasInterrupted && exitErr == nil && reply != "" {
		s.history = append(s.history, turnRecord{
			user:  clipHistoryText(userText, maxHistoryChars),
			reply: clipHistoryText(reply, maxHistoryChars),
		})
		if len(s.history) > maxHistoryTurns {
			s.history = slices.Clone(s.history[len(s.history)-maxHistoryTurns:])
		}
	}
	s.mu.Unlock()

	s.emit(agent.ItemCompleted{
		Item: agent.Item{
			ID:   itemID,
			Kind: agent.ItemAgent,
			Text: reply,
		},
	})

	switch {
	case wasInterrupted:
		s.emit(agent.TurnEnded{Status: agent.StatusInterrupted})
	case exitErr != nil:
		errMsg := exitErr.Error()
		if stderrTail != "" {
			errMsg = stderrTail
		}
		s.emit(agent.TurnEnded{Status: agent.StatusFailed, Message: errMsg})
	default:
		s.emit(agent.TurnEnded{Status: agent.StatusDone})
	}
}

func (s *cliSession) Respond(_ string, _ agent.Decision) error {
	return agent.ErrNoApproval
}

func (s *cliSession) Interrupt(_ context.Context) error {
	s.mu.Lock()
	p := s.running
	s.interrupted = true
	s.mu.Unlock()
	if p != nil {
		p.Stop(stopGrace)
	}
	return nil
}

func (s *cliSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	p := s.running
	s.mu.Unlock()
	if p != nil {
		p.Stop(stopGrace)
	}
	return nil
}

func (s *cliSession) emit(ev agent.Event) {
	if s.onEvent == nil {
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	s.onEvent(ev)
}

func (s *cliSession) buildPrompt(text string) string {
	var b strings.Builder
	if len(s.history) > 0 {
		var kept []string
		used := 0
		for i := len(s.history) - 1; i >= 0; i-- {
			h := s.history[i]
			entry := fmt.Sprintf("User: %s\nAssistant: %s\n\n", h.user, h.reply)
			if used+len(entry) > maxHistoryChars {
				break
			}
			kept = append(kept, entry)
			used += len(entry)
		}
		if len(kept) > 0 {
			slices.Reverse(kept)
			b.WriteString("Previous conversation context:\n")
			for _, entry := range kept {
				b.WriteString(entry)
			}
			b.WriteString("Current user request:\n")
		}
	}
	b.WriteString(text)
	return b.String()
}

func buildCommandArgs(template []string, prompt string) []string {
	out := make([]string, 0, len(template)+1)
	replaced := false
	for _, a := range template {
		if strings.Contains(a, "{prompt}") {
			out = append(out, strings.ReplaceAll(a, "{prompt}", prompt))
			replaced = true
		} else {
			out = append(out, a)
		}
	}
	if !replaced {
		out = append(out, prompt)
	}
	return out
}

func clipHistoryText(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "cli-" + hex.EncodeToString(b[:])
}
