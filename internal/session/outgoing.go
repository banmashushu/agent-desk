package session

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"agent-desk/internal/agent"
)

// MaxAttachments caps the files one message carries.
const MaxAttachments = 20

// ErrBadAttachment is returned for an attached file not named by an
// absolute path, or for too many of them.
var ErrBadAttachment = errors.New("session: attached files must be at most 20 absolute paths")

// outgoing is a message for the agent: text, and files the user attached.
// One with compact set is no message but the user's ask that the agent
// compact its context, kept in line with the messages around it.
type outgoing struct {
	text    string
	files   []string
	compact bool
	// control marks a command agent-desk sends for a session action (as
	// "/compact" for Claude and Antigravity): it goes as it is, and the
	// project's knowledge waits for the first real message.
	control bool
	// prefix is transient Turn-1 context (e.g. proactive project knowledge)
	// prepended only on the wire to the agent, never recorded in transcript.
	prefix string
	// resendID names the store's record of a user's message kept until
	// the agent takes it (resend.go); logged is set once the transcript
	// holds it on disk.
	resendID string
	logged   bool
	// user marks the user's own message, posted with one user item, whose
	// transcript row is itemID: so one held again after it was posted (as
	// while a turn runs) stays the user's, with its row (resend.go).
	user   bool
	itemID string
}

func newOutgoing(text string, files []string) (outgoing, error) {
	text = strings.TrimSpace(text)
	if text == "" && len(files) == 0 {
		return outgoing{}, agent.ErrEmptyMessage
	}
	if len(files) > MaxAttachments {
		return outgoing{}, ErrBadAttachment
	}
	for _, f := range files {
		if !filepath.IsAbs(f) || strings.ContainsAny(f, "\x00\n\r") {
			return outgoing{}, fmt.Errorf("%w: %q", ErrBadAttachment, filepath.Base(f))
		}
	}
	return outgoing{text: text, files: slices.Clone(files)}, nil
}

func (o outgoing) empty() bool { return o.text == "" && len(o.files) == 0 }

// real reports whether o is a message for the agent's work: not a
// compaction, nor a control command.
func (o outgoing) real() bool { return !o.empty() && !o.compact && !o.control }

// title is what names a session first sent this: its text, or else the
// first file's name.
func (o outgoing) title() string {
	if o.text == "" && len(o.files) > 0 {
		return filepath.Base(o.files[0])
	}
	return o.text
}

func (o outgoing) wireText() string {
	if o.prefix == "" {
		return o.text
	}
	if o.text == "" {
		return o.prefix
	}
	return o.prefix + "\n\n" + o.text
}

// sendTo hands the message to sess: the files as files to an agent that
// takes them, or else listed in the text.
func (o outgoing) sendTo(ctx context.Context, sess agent.Session) error {
	text := o.wireText()
	if len(o.files) == 0 {
		return sess.Send(ctx, text)
	}
	if fs, ok := sess.(agent.FileSender); ok {
		return fs.SendFiles(ctx, text, o.files)
	}
	return sess.Send(ctx, agent.WithFiles(text, o.files))
}
