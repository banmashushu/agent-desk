package view

import (
	"path/filepath"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// composerKey keys the composer's place in the chat column.
type composerKey string

const (
	maxFileCompletions  = 8
	maxSkillCompletions = 10
	maxPopupHeight      = 240
)

type completionItem struct {
	key    string
	label  string
	desc   string
	badge  string
	icon   *ui.SVG
	insert string
	// exact marks a slash command whose name already matches what was typed,
	// so Enter runs the command instead of only inserting a space.
	exact bool
	// pick makes the item a tag on the message, an agent to hand it to or
	// a workflow to send it through, in place of inserted text.
	pick *composerTarget
}

type activeCompletion struct {
	trigger byte // '/', '$', or '@'
	start   int  // byte offset of the trigger in the draft
	query   string
	token   string
	items   []completionItem
}

// completionToken finds an active '/', '$' or '@' token at the end of text.
func completionToken(text string) (trigger byte, start int, query string, ok bool) {
	if text == "" {
		return 0, 0, "", false
	}
	// If text ends with whitespace, the user finished the token.
	r := []rune(text)
	if unicode.IsSpace(r[len(r)-1]) {
		return 0, 0, "", false
	}
	// Find the start of the last whitespace-separated token.
	idx := strings.LastIndexFunc(text, unicode.IsSpace)
	start = idx + 1
	tok := text[start:]
	if len(tok) == 0 {
		return 0, 0, "", false
	}
	switch tok[0] {
	case '/':
		// Slash commands only trigger at the very start of the message.
		if start != 0 {
			return 0, 0, "", false
		}
		return '/', 0, tok[1:], true
	case '$', '@':
		return tok[0], start, tok[1:], true
	default:
		return 0, 0, "", false
	}
}

func (m *Model) activeCompletion(s agent.Snapshot, text string) (activeCompletion, bool) {
	trigger, start, query, ok := completionToken(text)
	if !ok {
		return activeCompletion{}, false
	}
	tok := string(trigger) + query
	fresh := tok != m.completeToken
	if fresh {
		m.completeToken = tok
		m.completeIdx = 0
		m.completeDismissed = false
	}
	if m.completeDismissed {
		return activeCompletion{}, false
	}
	var items []completionItem
	switch trigger {
	case '/':
		items = m.slashCompletions(s, query)
	case '$':
		items = m.skillCompletions(s, start, query)
	case '@':
		items = append(m.agentCompletions(query), m.fileCompletions(s, query)...)
	}
	if fresh && trigger == '/' && len(items) > 0 && items[0].pick != nil {
		// Only workflows match: the text may be the agent's own command,
		// as Codex's /review, so Enter sends it as typed unless the user
		// moves onto a workflow.
		m.completeIdx = -1
	}
	if len(items) > 0 && m.completeIdx >= len(items) {
		m.completeIdx = len(items) - 1
	}
	return activeCompletion{trigger: trigger, start: start, query: query, token: tok, items: items}, true
}

func (m *Model) slashCompletions(s agent.Snapshot, query string) []completionItem {
	typed := strings.ToLower(query)
	seen := map[string]bool{}
	var out []completionItem
	for _, cmd := range m.slashCommands(s) {
		if strings.HasPrefix(cmd.name, typed) {
			seen[strings.ToLower(cmd.name)] = true
			out = append(out, completionItem{
				key:    "/" + cmd.name,
				label:  cmd.usage(),
				desc:   cmd.desc,
				insert: "/" + cmd.name + " ",
				exact:  typed == strings.ToLower(cmd.name),
			})
		}
	}
	// Append agent skills/native commands when typing '/'.
	skills := matchSkills(m.core.Skills(s.Provider, s.Cwd), typed, maxSkillCompletions)
	for _, sk := range skills {
		if seen[strings.ToLower(sk.Name)] {
			continue
		}
		prefix := agent.CapabilitiesFor(s.Provider).SkillPrefix
		if prefix == "" {
			prefix = "/"
		}
		usage := prefix + sk.Name
		if sk.Hint != "" {
			usage += " " + sk.Hint
		}
		out = append(out, completionItem{
			key:    "skill:" + sk.Name,
			label:  usage,
			desc:   sk.Description,
			badge:  sk.Source,
			icon:   lucide.Sparkles(),
			insert: prefix + sk.Name + " ",
			exact:  prefix == "/" && typed == strings.ToLower(sk.Name),
		})
	}
	return append(out, m.workflowCompletions(query)...)
}

func (m *Model) skillCompletions(s agent.Snapshot, start int, query string) []completionItem {
	skills := matchSkills(m.core.Skills(s.Provider, s.Cwd), strings.ToLower(query), maxSkillCompletions)
	out := make([]completionItem, 0, len(skills))
	for _, sk := range skills {
		prefix := "$"
		if agent.CapabilitiesFor(s.Provider).SkillPrefix == "/" && start == 0 {
			prefix = "/"
		}
		usage := "$" + sk.Name
		if sk.Hint != "" {
			usage += " " + sk.Hint
		}
		out = append(out, completionItem{
			key:    "$" + sk.Name,
			label:  usage,
			desc:   sk.Description,
			badge:  sk.Source,
			icon:   lucide.Sparkles(),
			insert: prefix + sk.Name + " ",
		})
	}
	return out
}

func (m *Model) fileCompletions(s agent.Snapshot, query string) []completionItem {
	matches := matchWorkspaceFiles(m.workspaceFiles(s.Cwd), query, maxFileCompletions)
	out := make([]completionItem, 0, len(matches))
	for _, rel := range matches {
		icon := lucide.File()
		if agent.ImageType(rel) != "" {
			icon = lucide.Image()
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." {
			dir = ""
		}
		out = append(out, completionItem{
			key:    "@" + rel,
			label:  filepath.Base(rel),
			desc:   dir,
			icon:   icon,
			insert: "@" + rel + " ",
		})
	}
	return out
}

func matchSkills(skills []agent.Skill, query string, limit int) []agent.Skill {
	if len(skills) == 0 || limit <= 0 {
		return nil
	}
	if query == "" {
		if len(skills) > limit {
			return skills[:limit]
		}
		return skills
	}
	var prefix, sub, desc []agent.Skill
	for _, sk := range skills {
		name := strings.ToLower(sk.Name)
		switch {
		case strings.HasPrefix(name, query):
			prefix = append(prefix, sk)
		case strings.Contains(name, query):
			sub = append(sub, sk)
		case strings.Contains(strings.ToLower(sk.Description), query):
			desc = append(desc, sk)
		}
	}
	all := append(append(prefix, sub...), desc...)
	if len(all) > limit {
		all = all[:limit]
	}
	return all
}

func applyCompletion(text string, start int, insert string) string {
	if start < 0 || start > len(text) {
		return insert
	}
	return text[:start] + insert
}

// slashHints shows the active completion popup (/, $, or @) above the
// composer; clicking or pressing Tab/Enter inserts the highlighted item.
func (m *Model) slashHints(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ac, ok := m.activeCompletion(s, *m.draft(s.ID))
	if !ok {
		return
	}
	if len(ac.items) == 0 {
		// For '/' stay silent when no command matches (unknown agent commands
		// are allowed as-is); for '@' and '$' show a brief empty state.
		if ac.trigger == '/' {
			return
		}
		empty := locales.CompleteFilesEmpty()
		if ac.trigger == '$' {
			empty = locales.CompleteSkillsEmpty()
		}
		ui.Box(c).Margin(0, 16, 6, 16).Padding(8, 12).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgElevated).Children(func() {
			ui.Text(c, empty).FontSize(12).TextColor(tk.TextDescription)
		})
		return
	}
	ui.Column(c).Margin(0, 16, 6, 16).Padding(4).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgElevated).Children(func() {
		ui.Scroll(c).MaxHeight(maxPopupHeight).Gap(1).Children(func() {
			for i, item := range ac.items {
				row := m.completionRow(c.Key(itemKey(item.key)), tk, s.ID, ac.start, item, i == m.completeIdx)
				if i == m.completeIdx && m.completeShown != i {
					// Only as the highlight moves, so the list scrolls freely.
					row.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollNearest})
					m.completeShown = i
				}
			}
		})
	})
}

func (m *Model) completionRow(c *ui.Context, tk *theme.Tokens, id string, start int, item completionItem, selected bool) ui.Element {
	// Justify Start: a button centres what it holds, which left a row with
	// no description in the middle of the list.
	row := ui.ButtonBase(c).Label(item.label).Row().Gap(8).Padding(5, 8).Radius(tk.BorderRadiusSM).
		Justify(ui.Start).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if selected {
		row.Background(tk.FillSecondary)
	} else if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	row.Children(func() {
		if item.icon != nil {
			ui.Icon(c, item.icon).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
		}
		label := ui.Text(c, item.label).FontSize(12).TextColor(tk.Text).Shrink(0)
		if item.pick == nil {
			label.Font("monospace")
		}
		if item.badge != "" {
			display.Tag(c, item.badge, display.TagProps{Size: theme.Small, Variant: display.TagBorderless}).Shrink(0)
		}
		if item.desc != "" {
			ui.Text(c, item.desc).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextDescription).SingleLine()
		}
	})
	if row.Clicked() {
		draft := m.draft(id)
		*draft = m.acceptCompletion(id, *draft, start, item)
		m.completeIdx = 0
		m.completeDismissed = false
		m.focusComposer = true
	}
	return row
}

// insertTrigger appends a trigger ('@' or '$') to session id's draft to open
// the file or skill completion popup.
func (m *Model) insertTrigger(id string, trigger byte) {
	draft := m.draft(id)
	cur := *draft
	if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") {
		cur += " "
	}
	*draft = cur + string(trigger)
	m.completeDismissed = false
	m.completeIdx = 0
	m.focusComposer = true
}

// insertFileMention appends an @relPath reference to session id's draft.
func (m *Model) insertFileMention(id, relPath string) {
	if relPath == "" {
		return
	}
	draft := m.draft(id)
	cur := *draft
	if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") {
		cur += " "
	}
	*draft = cur + "@" + filepath.ToSlash(relPath) + " "
	m.focusComposer = true
}
