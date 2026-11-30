package codex

import (
	"context"
	"errors"

	"agent-desk/internal/agent"
	"agent-desk/internal/jsonrpc"
)

// Send starts a turn, or steers the running one: Codex adds the text to the
// turn in progress.
func (t *thread) Send(ctx context.Context, text string) error {
	return t.SendFiles(ctx, text, nil)
}

// SendFiles sends text with attached files: Codex sees the images and
// reads the other files itself.
func (t *thread) SendFiles(ctx context.Context, text string, files []string) error {
	t.mu.Lock()
	closed, running := t.closed, t.turnID
	t.mu.Unlock()
	if closed {
		return agent.ErrClosed
	}
	input := userInput(text, files)
	if running != "" {
		err := t.client.call(ctx, "turn/steer", map[string]any{
			"threadId": t.id, "expectedTurnId": running, "input": input,
		}, nil)
		var rpcErr *jsonrpc.Error
		if err == nil || !errors.As(err, &rpcErr) {
			return err
		}
		// The turn ended before the steer arrived: start a new one.
	}
	var res struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := t.client.call(ctx, "turn/start", t.turnParams(input), &res); err != nil {
		return err
	}
	t.mu.Lock()
	if res.Turn.ID != "" && res.Turn.ID != t.endedTurn {
		t.turnID = res.Turn.ID
	}
	t.mu.Unlock()
	return nil
}

// userInput is a message as Codex takes it: its images, then its text,
// which lists the other files.
func userInput(text string, files []string) []map[string]any {
	images, others := agent.SplitImages(files, 0)
	input := make([]map[string]any, 0, len(images)+1)
	for _, p := range images {
		input = append(input, map[string]any{"type": "localImage", "path": p})
	}
	if text = agent.WithFiles(text, others); text != "" || len(input) == 0 {
		input = append(input, map[string]any{"type": "text", "text": text, "text_elements": []any{}})
	}
	return input
}
