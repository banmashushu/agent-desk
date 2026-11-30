package agent

import "slices"

// Decision is the user's answer to an approval request.
type Decision string

const (
	// Allow lets the action run this once.
	Allow Decision = "allow"
	// AllowForSession lets this action, and ones like it, run for the rest
	// of the session.
	AllowForSession Decision = "allowForSession"
	// Deny refuses the action; the agent carries on without it.
	Deny Decision = "deny"
	// DenyAndStop refuses the action and stops the turn.
	DenyAndStop Decision = "denyAndStop"
)

// Valid reports whether d is a known decision.
func (d Decision) Valid() bool {
	switch d {
	case Allow, AllowForSession, Deny, DenyAndStop:
		return true
	}
	return false
}

// ApprovalKind is what an approval request is about.
type ApprovalKind string

const (
	ApprovalCommand     ApprovalKind = "command"
	ApprovalFileChange  ApprovalKind = "fileChange"
	ApprovalPermissions ApprovalKind = "permissions"
	ApprovalTool        ApprovalKind = "tool"
	// ApprovalTerminalInput is input for a command that already runs.
	ApprovalTerminalInput ApprovalKind = "terminalInput"
	// ApprovalQuestion asks the user structured questions whose answers go
	// back to the agent.
	ApprovalQuestion ApprovalKind = "question"
)

// QuestionOption is one suggested answer to a Question.
type QuestionOption struct {
	Label       string
	Description string
}

// Question is one structured question an agent asks the user.
type Question struct {
	ID          string
	Header      string
	Text        string
	Options     []QuestionOption
	MultiSelect bool
	AllowOther  bool
	Secret      bool
}

// AccessKind is a kind of access outside the sandbox.
type AccessKind string

const (
	AccessNetwork AccessKind = "network"
	AccessRead    AccessKind = "read"
	AccessWrite   AccessKind = "write"
	// AccessDeny takes access away; it never widens what the agent may do.
	AccessDeny AccessKind = "deny"
)

// Access is access that allowing a request also grants.
type Access struct {
	Kind AccessKind
	// Path is what the access covers: a path, a glob, or a named place such
	// as "/" or "$TMPDIR". Network access has none.
	Path string
}

// Approval is an action waiting for the user's yes or no.
type Approval struct {
	ID   string
	Kind ApprovalKind
	// Title is the command, the files, or the tool to approve, exactly as
	// it will run.
	Title string
	// Detail is why the agent asks, or where the action runs.
	Detail string
	// Access is everything allowing also grants beyond the sandbox, so the
	// user sees all of it before saying yes.
	Access []Access
	// Options are the decisions the agent accepts for this request.
	Options []Decision
	// Partial marks a request asking for more than agent-desk can show;
	// its Options are only refusals.
	Partial bool
	// Questions are the structured questions an ApprovalQuestion asks.
	Questions []Question
}

// Offers reports whether the request accepts d.
func (a Approval) Offers(d Decision) bool {
	return slices.Contains(a.Options, d)
}

// WithApproval returns s with a waiting on the user; an approval with the
// same ID is replaced.
func (s Snapshot) WithApproval(a Approval) Snapshot {
	out := make([]Approval, 0, len(s.Approvals)+1)
	for _, x := range s.Approvals {
		if x.ID != a.ID {
			out = append(out, x)
		}
	}
	s.Approvals = append(out, a)
	return s
}

// WithoutApproval returns s without the approval with the given ID.
func (s Snapshot) WithoutApproval(id string) Snapshot {
	if !slices.ContainsFunc(s.Approvals, func(a Approval) bool { return a.ID == id }) {
		return s
	}
	out := make([]Approval, 0, len(s.Approvals))
	for _, a := range s.Approvals {
		if a.ID != id {
			out = append(out, a)
		}
	}
	s.Approvals = out
	return s
}
