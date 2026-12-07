package view

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

const (
	discussionMinMembers = 2
	discussionMaxMembers = 5
)

type discussionKey string

type discussionMember struct {
	id        string
	provider  agent.Provider
	role      string
	moderator bool
	sessionID string
}

type discussionTurn struct {
	kind      string // "user", "round", "agent", "summary"
	round     int
	label     string
	provider  agent.Provider
	sessionID string
	itemIndex int // index into the member session's agent messages (0-based)
	text      string
}

type discussionState struct {
	open         bool
	started      bool
	starting     bool
	cwd          string
	topic        string
	followUp     string
	problem      string
	round        int
	members      []discussionMember
	turns        []discussionTurn
	summaryReady bool
	summaryID    string
	summaryIdx   int
	memberSeq    int
}

var defaultDiscussionRoles = []string{
	"Architect",
	"Reviewer",
	"Pragmatist",
	"Security",
	"Performance",
}

// OpenDiscussion opens the multi-agent Group Discussion workspace page.
// If a discussion is already running, it re-opens that live discussion.
func (m *Model) OpenDiscussion() {
	m.showSession()
	if m.discussion.started {
		m.discussion.open = true
		return
	}
	cwd := m.lastCwd
	if s, ok := m.Selected(); ok && projectOf(s) != "" {
		cwd = projectOf(s)
	}
	if cwd == "" {
		cwd = m.home
	}
	providers := m.core.Providers()
	var members []discussionMember
	for i, p := range providers {
		if i >= discussionMaxMembers {
			break
		}
		role := defaultDiscussionRoles[i%len(defaultDiscussionRoles)]
		members = append(members, discussionMember{
			id:        "dm-" + strconv.Itoa(i+1),
			provider:  p,
			role:      role,
			moderator: i == 0,
		})
	}
	// If only one provider is configured, still let the user debate with 2 distinct roles.
	if len(members) == 1 && len(providers) == 1 {
		members = append(members, discussionMember{
			id:       "dm-2",
			provider: providers[0],
			role:     defaultDiscussionRoles[1],
		})
	}
	m.discussion = discussionState{
		open:      true,
		cwd:       cwd,
		members:   members,
		memberSeq: len(members),
	}
}

func (m *Model) resetDiscussion() {
	cwd := m.discussion.cwd
	m.discussion = discussionState{}
	if cwd != "" {
		m.lastCwd = cwd
	}
	m.OpenDiscussion()
}

func (m *Model) addDiscussionMember() {
	if len(m.discussion.members) >= discussionMaxMembers {
		return
	}
	providers := m.core.Providers()
	if len(providers) == 0 {
		return
	}
	idx := len(m.discussion.members)
	p := providers[idx%len(providers)]
	m.discussion.memberSeq++
	m.discussion.members = append(m.discussion.members, discussionMember{
		id:        "dm-" + strconv.Itoa(m.discussion.memberSeq),
		provider:  p,
		role:      defaultDiscussionRoles[idx%len(defaultDiscussionRoles)],
		moderator: len(m.discussion.members) == 0,
	})
}

func (m *Model) removeDiscussionMember(id string) {
	if len(m.discussion.members) <= discussionMinMembers {
		return
	}
	var next []discussionMember
	hadMod := false
	for _, mem := range m.discussion.members {
		if mem.id == id {
			continue
		}
		if mem.moderator {
			hadMod = true
		}
		next = append(next, mem)
	}
	if !hadMod && len(next) > 0 {
		next[0].moderator = true
	}
	m.discussion.members = next
}

func (m *Model) setDiscussionModerator(id string) {
	for i := range m.discussion.members {
		m.discussion.members[i].moderator = m.discussion.members[i].id == id
	}
}

func (m *Model) discussionModerator() (discussionMember, bool) {
	for _, mem := range m.discussion.members {
		if mem.moderator {
			return mem, true
		}
	}
	if len(m.discussion.members) > 0 {
		return m.discussion.members[0], true
	}
	return discussionMember{}, false
}

// strictPermissionWithin returns the freest permission supported by p that does
// not exceed desired's freedom level. If p cannot enforce desired or a stricter
// mode, it refuses with agent.ErrPermissionUnsupported rather than silently
// widening freedom.
func strictPermissionWithin(p agent.Provider, desired agent.Permission) (agent.Permission, error) {
	if desired == "" {
		desired = agent.PermissionAsk
	}
	if perm, ok := agent.SupportedWithin(p, agent.Freedom(p, desired)); ok {
		return perm, nil
	}
	return "", fmt.Errorf("%s: %w (%s)", providerName(p), agent.ErrPermissionUnsupported, desired)
}

// discussionPage renders the full-page Group Discussion workspace (setup or
// live multi-round debate transcript + Moderator Discussion Summary card).
func (m *Model) discussionPage(c *ui.Context, tk *theme.Tokens) {
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	ui.Box(c).Grow(1).Basis(0).MinWidth(0).Padding(0, 8, 8, 0).Children(func() {
		ui.Column(c).Fill().Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
			Border(1, edge).Clip().Children(func() {
			if !m.discussion.started {
				m.discussionSetupView(c, tk)
				return
			}
			m.discussionLiveView(c, tk)
		})
	})
}

func (m *Model) discussionSetupView(c *ui.Context, tk *theme.Tokens) {
	providers := m.core.Providers()
	// Top bar.
	ui.Row(c).Shrink(0).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, lucide.MessagesSquare()).FontSize(16).TextColor(tk.Primary).Shrink(0)
		ui.Text(c, locales.DiscussionTitle()).Grow(1).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text).SingleLine()
		display.Tag(c, locales.DiscussionReadOnlyBadge(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
		if action.ActionIcon(c.Key(discussionKey("close-setup")), lucide.X(), small(locales.NewSessionCancel())).Clicked() {
			m.discussion.open = false
		}
	})
	ui.Box(c).Height(1).Background(tk.BorderSecondary)

	ui.Scroll(c).Grow(1).Basis(0).Padding(20, 24).Children(func() {
		ui.Column(c).MaxWidth(760).Gap(16).Children(func() {
			ui.Text(c, locales.DiscussionDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)

			// Project folder.
			ui.Column(c).Gap(6).Children(func() {
				formLabel(c, tk, locales.NewSessionFolder())
				field.Input(c, &m.discussion.cwd, field.InputProps{Placeholder: "/path/to/project"}).Label(locales.NewSessionFolder())
			})

			// Participants (2-5) with role & moderator toggle.
			ui.Column(c).Gap(8).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.DiscussionParticipants()).Grow(1).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text)
					if len(m.discussion.members) < discussionMaxMembers && len(providers) > 0 {
						if action.Button(c.Key(discussionKey("add-member")), locales.DiscussionAddMember(), action.ButtonProps{
							Size: theme.Small,
						}).Clicked() {
							m.addDiscussionMember()
						}
					}
				})
				for i := range m.discussion.members {
					mem := &m.discussion.members[i]
					ui.Row(c.Key(discussionKey("mem:"+mem.id))).Padding(8, 10).Gap(8).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						providerAvatar(c, tk, mem.provider, agent.StatusIdle, 24)
						// Cycle provider button.
						pBtn := ui.ButtonBase(c.Key(discussionKey("prov:"+mem.id))).Label(providerName(mem.provider)+" "+mem.id).
							Row().Gap(4).Padding(4, 8).Radius(tk.BorderRadiusSM).Background(tk.BgContainer).
							Border(1, tk.BorderSecondary).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						pBtn.Children(func() {
							ui.Text(c, providerName(mem.provider)).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
							if len(providers) > 1 {
								ui.Icon(c, lucide.ChevronDown()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
							}
						})
						if pBtn.Clicked() && len(providers) > 1 {
							curIdx := 0
							for pi, p := range providers {
								if p == mem.provider {
									curIdx = pi
									break
								}
							}
							mem.provider = providers[(curIdx+1)%len(providers)]
						}
						// Role input.
						ui.Box(c).Grow(1).MinWidth(0).Children(func() {
							field.Input(c.Key(discussionKey("role:"+mem.id)), &mem.role, field.InputProps{
								Size:        theme.Small,
								Placeholder: locales.DiscussionRolePlaceholder(),
							}).Label(locales.DiscussionRolePlaceholder() + " " + mem.id)
						})
						// Moderator toggle.
						if mem.moderator {
							display.Tag(c, locales.DiscussionModerator(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
						} else if action.Button(c.Key(discussionKey("mod:"+mem.id)), locales.DiscussionSetModerator(), action.ButtonProps{
							Size: theme.Small, Variant: action.Text,
						}).Shrink(0).Clicked() {
							m.setDiscussionModerator(mem.id)
						}
						if len(m.discussion.members) > discussionMinMembers {
							if action.ActionIcon(c.Key(discussionKey("rm:"+mem.id)), lucide.Trash2(), small(locales.SettingsAgentsDelete())).Clicked() {
								m.removeDiscussionMember(mem.id)
							}
						}
					})
				}
			})

			// Topic textarea.
			ui.Column(c).Gap(6).Children(func() {
				formLabel(c, tk, locales.DiscussionTopicLabel())
				field.TextArea(c.Key(discussionKey("topic")), &m.discussion.topic, field.TextAreaProps{
					Placeholder: locales.DiscussionTopicPlaceholder(),
					MinRows:     3,
					MaxRows:     8,
				}).Label(locales.DiscussionTopicLabel())
			})

			if m.discussion.starting {
				ui.Text(c, locales.DiscussionStarting()).FontSize(tk.FontSizeSM).TextColor(tk.Primary)
			}
			if m.discussion.problem != "" {
				ui.Text(c, m.discussion.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}

			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if action.Button(c, locales.NewSessionCancel(), action.ButtonProps{}).Clicked() {
					m.discussion.open = false
				}
				if action.Button(c.Key(discussionKey("start")), locales.DiscussionStart(), action.ButtonProps{
					Variant: action.Primary,
				}).Disabled(m.discussion.starting).Clicked() {
					m.startDiscussion()
				}
			})
		})
	})
}

func (m *Model) discussionLiveView(c *ui.Context, tk *theme.Tokens) {
	anyBusy := m.discussionAnyBusy()

	// Header with title, live member status pills, and controls.
	ui.Column(c).Shrink(0).Children(func() {
		ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.MessagesSquare()).FontSize(15).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, firstLine(m.discussion.topic)).Grow(1).MinWidth(0).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text).SingleLine()
			display.Tag(c, locales.DiscussionRound(strconv.Itoa(m.discussion.round)), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			display.Tag(c, locales.DiscussionReadOnlyBadge(), display.TagProps{Size: theme.Small}).Shrink(0)
			if action.Button(c.Key(discussionKey("next-round")), locales.DiscussionNextRound(), action.ButtonProps{
				Size: theme.Small,
			}).Disabled(anyBusy).Shrink(0).Clicked() {
				m.runDiscussionCrossCritique()
			}
			if action.Button(c.Key(discussionKey("summarize")), locales.DiscussionSummarize(), action.ButtonProps{
				Size: theme.Small, Variant: action.Primary,
			}).Disabled(anyBusy).Shrink(0).Clicked() {
				m.runDiscussionSummary()
			}
			if action.Button(c.Key(discussionKey("new")), locales.DiscussionNew(), action.ButtonProps{
				Size: theme.Small, Variant: action.Text,
			}).Shrink(0).Clicked() {
				m.resetDiscussion()
			}
			if action.ActionIcon(c.Key(discussionKey("close-live")), lucide.X(), small(locales.NewSessionCancel())).Clicked() {
				m.discussion.open = false
			}
		})

		// Antumi-style live member status pills strip.
		ui.Row(c).Padding(0, 16, 10, 16).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for _, mem := range m.discussion.members {
				snap, ok := m.session(mem.sessionID)
				st := agent.StatusIdle
				if ok {
					st = snap.Status
				}
				pill := ui.ButtonBase(c.Key(discussionKey("pill:"+mem.id))).Label(mem.displayName()).
					Row().Gap(6).Padding(4, 9).Radius(999).Background(tk.FillQuaternary).
					Border(1, tk.BorderSecondary).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if pill.Hovered() {
					pill.Background(tk.FillTertiary)
				}
				pill.Children(func() {
					providerAvatar(c, tk, mem.provider, st, 18)
					ui.Text(c, mem.displayName()).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
					if mem.moderator {
						display.Tag(c, locales.DiscussionModerator(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
					}
					if ok {
						display.Tag(c, sessionStatus(snap), display.TagProps{Size: theme.Small, Color: sessionStatusColor(snap)}).Shrink(0)
					}
				})
				if pill.Clicked() {
					// Clicking a member pill appends @Name to the follow-up input for targeted questioning.
					cur := strings.TrimSpace(m.discussion.followUp)
					mention := "@" + mem.role
					if mem.role == "" {
						mention = "@" + providerName(mem.provider)
					}
					if cur == "" {
						m.discussion.followUp = mention + " "
					} else {
						m.discussion.followUp = cur + " " + mention + " "
					}
				}
			}
		})
		ui.Box(c).Height(1).Background(tk.BorderSecondary)
	})

	// Interleaved discussion timeline + Moderator Discussion Summary card.
	ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Padding(16, 20).Children(func() {
		ui.Column(c).MaxWidth(860).Gap(12).Children(func() {
			for i, turn := range m.discussion.turns {
				switch turn.kind {
				case "round":
					ui.Row(c.Key(discussionKey("rnd:"+strconv.Itoa(i)))).Gap(10).AlignItems(ui.Center).Padding(4, 0).Children(func() {
						ui.Box(c).Grow(1).Height(1).Background(tk.BorderSecondary)
						ui.Text(c, locales.DiscussionRound(strconv.Itoa(turn.round))).FontSize(11).FontWeight(600).TextColor(tk.TextTertiary).SingleLine()
						ui.Box(c).Grow(1).Height(1).Background(tk.BorderSecondary)
					})
				case "user":
					ui.Row(c.Key(discussionKey("usr:"+strconv.Itoa(i)))).Justify(ui.End).Children(func() {
						ui.Box(c).MaxWidth(640).Padding(10, 14).Radius(tk.BorderRadiusLG).
							Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder).Children(func() {
							ui.Text(c, turn.text).FontSize(tk.FontSize).TextColor(tk.Text)
						})
					})
				case "agent":
					m.discussionAgentCard(c.Key(discussionKey("agt:"+strconv.Itoa(i))), tk, turn)
				}
			}

			if m.discussion.summaryReady {
				m.discussionSummaryCard(c, tk)
			}
		})
	})

	// Bottom follow-up composer (interject or @mention a specific panelist)
	// plus a sticky "Create Task from Conclusion" banner once the summary is ready.
	ui.Column(c).Shrink(0).Children(func() {
		if m.discussion.summaryReady {
			if body, busy := m.discussionTurnBody(discussionTurn{
				sessionID: m.discussion.summaryID,
				itemIndex: m.discussion.summaryIdx,
			}); !busy && body != "" {
				ui.Box(c).Height(1).Background(tk.PrimaryBorder)
				ui.Row(c).Padding(8, 16).Gap(10).AlignItems(ui.Center).Background(tk.PrimaryBg).Children(func() {
					ui.Icon(c, lucide.Sparkles()).FontSize(14).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, locales.DiscussionSummaryTitle()+" · "+firstLine(body)).Grow(1).MinWidth(0).
						FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
					if action.Button(c.Key(discussionKey("create-task-bar")), locales.DiscussionCreateTask(), action.ButtonProps{
						Size: theme.Small, Variant: action.Primary,
					}).Shrink(0).Clicked() {
						m.createTaskFromDiscussion(body)
					}
				})
			}
		}
		ui.Box(c).Height(1).Background(tk.BorderSecondary)
		ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				field.Input(c.Key(discussionKey("followup")), &m.discussion.followUp, field.InputProps{
					Placeholder: locales.DiscussionFollowUpPlaceholder(),
				}).Label(locales.DiscussionFollowUpPlaceholder())
			})
			if action.Button(c.Key(discussionKey("send")), locales.DiscussionSend(), action.ButtonProps{
				Variant: action.Primary,
			}).Disabled(anyBusy || strings.TrimSpace(m.discussion.followUp) == "").Shrink(0).Clicked() {
				m.sendDiscussionFollowUp()
			}
		})
	})
}

func (m *Model) discussionAgentCard(c *ui.Context, tk *theme.Tokens, turn discussionTurn) {
	body, busy := m.discussionTurnBody(turn)
	ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Radius(tk.BorderRadiusLG).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			st := agent.StatusDone
			if busy {
				st = agent.StatusWorking
			}
			providerAvatar(c, tk, turn.provider, st, 22)
			ui.Text(c, turn.label).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text).SingleLine()
			if busy {
				display.Tag(c, locales.StatusWorking(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			}
			ui.Spacer(c)
			if turn.sessionID != "" {
				if action.Button(c.Key(discussionKey("open:"+turn.sessionID+":"+strconv.Itoa(turn.itemIndex))), locales.ChildCardOpen(), action.ButtonProps{
					Size: theme.Small, Variant: action.Text,
				}).Shrink(0).Clicked() {
					m.discussion.open = false
					m.OpenSession(turn.sessionID)
				}
			}
		})
		if body == "" {
			ui.Text(c, locales.DiscussionWaiting()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		} else {
			ui.Text(c, body).FontSize(tk.FontSize).LineHeight(1.5).TextColor(tk.Text)
		}
	})
}

func (m *Model) discussionSummaryCard(c *ui.Context, tk *theme.Tokens) {
	body, busy := m.discussionTurnBody(discussionTurn{
		sessionID: m.discussion.summaryID,
		itemIndex: m.discussion.summaryIdx,
	})
	ui.Column(c.Key(discussionKey("summary-card"))).FillWidth().Padding(14, 16).Gap(10).
		Radius(tk.BorderRadiusLG).Background(tk.FillQuaternary).Border(1, tk.PrimaryBorder).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Sparkles()).FontSize(15).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.DiscussionSummaryTitle()).Grow(1).FontSize(tk.FontSize).FontWeight(600).TextColor(tk.Text)
			if busy {
				display.Tag(c, locales.StatusWorking(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			} else if body != "" {
				if action.Button(c.Key(discussionKey("create-task")), locales.DiscussionCreateTask(), action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Shrink(0).Clicked() {
					m.createTaskFromDiscussion(body)
				}
			}
		})
		if body == "" {
			ui.Text(c, locales.DiscussionWaiting()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		} else {
			ui.Text(c, body).FontSize(tk.FontSize).LineHeight(1.55).TextColor(tk.Text)
		}
	})
}

func (mem discussionMember) displayName() string {
	p := providerName(mem.provider)
	if strings.TrimSpace(mem.role) == "" {
		return p
	}
	return mem.role + " (" + p + ")"
}

func (m *Model) discussionAnyBusy() bool {
	for _, mem := range m.discussion.members {
		if snap, ok := m.session(mem.sessionID); ok && snap.AtWork() {
			return true
		}
	}
	return false
}

// discussionTurnBody resolves the live text of the turn.itemIndex-th agent
// reply in turn.sessionID, falling back to any static text.
func (m *Model) discussionTurnBody(turn discussionTurn) (string, bool) {
	if turn.sessionID == "" {
		return turn.text, false
	}
	snap, ok := m.session(turn.sessionID)
	if !ok {
		return turn.text, false
	}
	agentCount := 0
	var matched string
	for _, it := range snap.Items {
		if it.Kind != agent.ItemAgent {
			continue
		}
		if agentCount == turn.itemIndex {
			matched = strings.TrimSpace(it.Text)
			break
		}
		agentCount++
	}
	busy := snap.AtWork() && agentCount <= turn.itemIndex
	if matched == "" && snap.Status == agent.StatusFailed {
		for i := len(snap.Items) - 1; i >= 0; i-- {
			if strings.TrimSpace(snap.Items[i].Text) != "" {
				return strings.TrimSpace(snap.Items[i].Text), false
			}
		}
	}
	return matched, busy
}

func (m *Model) agentReplyCount(sessionID string) int {
	snap, ok := m.session(sessionID)
	if !ok {
		return 0
	}
	n := 0
	for _, it := range snap.Items {
		if it.Kind == agent.ItemAgent {
			n++
		}
	}
	return n
}

func (m *Model) startDiscussion() {
	if m.discussion.starting {
		return
	}
	if len(m.discussion.members) < discussionMinMembers {
		m.discussion.problem = locales.DiscussionNeedTwo()
		return
	}
	topic := strings.TrimSpace(m.discussion.topic)
	if topic == "" {
		m.discussion.problem = locales.DiscussionNeedTopic()
		return
	}
	cwd := strings.TrimSpace(m.discussion.cwd)
	if cwd == "" {
		cwd = m.home
	}
	m.discussion.starting = true
	m.discussion.problem = ""

	members := append([]discussionMember(nil), m.discussion.members...)
	perms := make([]agent.Permission, len(members))
	for i, mem := range members {
		perm, err := strictPermissionWithin(mem.provider, agent.PermissionPlan)
		if err != nil {
			m.discussion.starting = false
			m.discussion.problem = err.Error()
			return
		}
		perms[i] = perm
	}
	run := func() ([]discussionMember, error) {
		created := make([]discussionMember, len(members))
		for i, mem := range members {
			title := "Discussion · " + mem.displayName()
			id, err := m.core.NewSession(app.NewSessionRequest{
				Provider:   mem.provider,
				Cwd:        cwd,
				Permission: perms[i],
			})
			if err != nil {
				return nil, fmt.Errorf("%s: %w", mem.displayName(), err)
			}
			_ = m.core.Rename(id, title)
			mem.sessionID = id
			created[i] = mem
			prompt := fmt.Sprintf(
				"You are participating in a READ-ONLY multi-agent architecture & engineering discussion.\n"+
					"Your assigned role: %s.\n"+
					"Do NOT modify any files or run destructive commands. Inspect the repository if helpful, then give a concise, structured technical opinion with trade-offs and concrete recommendations.\n\n"+
					"Topic:\n%s",
				mem.displayName(), topic,
			)
			if err := m.core.Send(id, prompt); err != nil {
				slog.Warn("discussion initial send failed", "member", mem.displayName(), "error", err)
			}
		}
		return created, nil
	}

	finish := func(created []discussionMember, err error) {
		m.discussion.starting = false
		if err != nil {
			m.discussion.problem = err.Error()
			return
		}
		m.discussion.started = true
		m.discussion.round = 1
		m.discussion.members = created
		m.discussion.turns = []discussionTurn{
			{kind: "user", text: topic},
			{kind: "round", round: 1},
		}
		for _, mem := range created {
			m.discussion.turns = append(m.discussion.turns, discussionTurn{
				kind:      "agent",
				round:     1,
				label:     mem.displayName(),
				provider:  mem.provider,
				sessionID: mem.sessionID,
				itemIndex: 0,
			})
		}
		m.Refresh()
	}

	if m.post == nil {
		created, err := run()
		finish(created, err)
		return
	}
	post := m.post
	m.background(func() {
		created, err := run()
		post(func() { finish(created, err) })
	})
}

func (m *Model) latestMemberOutputs() map[string]string {
	out := map[string]string{}
	for _, mem := range m.discussion.members {
		snap, ok := m.session(mem.sessionID)
		if !ok {
			continue
		}
		for i := len(snap.Items) - 1; i >= 0; i-- {
			if snap.Items[i].Kind == agent.ItemAgent && strings.TrimSpace(snap.Items[i].Text) != "" {
				out[mem.id] = strings.TrimSpace(snap.Items[i].Text)
				break
			}
		}
	}
	return out
}

func (m *Model) runDiscussionCrossCritique() {
	if m.discussionAnyBusy() || len(m.discussion.members) == 0 {
		return
	}
	latest := m.latestMemberOutputs()
	m.discussion.round++
	round := m.discussion.round
	m.discussion.turns = append(m.discussion.turns, discussionTurn{kind: "round", round: round})

	for _, mem := range m.discussion.members {
		var peers strings.Builder
		for _, other := range m.discussion.members {
			if other.id == mem.id {
				continue
			}
			if txt := latest[other.id]; txt != "" {
				fmt.Fprintf(&peers, "### %s\n%s\n\n", other.displayName(), txt)
			}
		}
		prompt := fmt.Sprintf(
			"Round %d (Cross-Critique, READ-ONLY):\nHere are the other panelists' latest positions:\n\n%s"+
				"Critique weak assumptions, highlight points of agreement, and refine your concrete recommendation concisely.",
			round, peers.String(),
		)
		nextIdx := m.agentReplyCount(mem.sessionID)
		m.discussion.turns = append(m.discussion.turns, discussionTurn{
			kind:      "agent",
			round:     round,
			label:     mem.displayName(),
			provider:  mem.provider,
			sessionID: mem.sessionID,
			itemIndex: nextIdx,
		})
		sid := mem.sessionID
		if m.post == nil {
			_ = m.core.Send(sid, prompt)
		} else {
			core := m.core
			m.background(func() { _ = core.Send(sid, prompt) })
		}
	}
	m.Refresh()
}

func (m *Model) sendDiscussionFollowUp() {
	text := strings.TrimSpace(m.discussion.followUp)
	if text == "" || m.discussionAnyBusy() {
		return
	}
	m.discussion.followUp = ""
	m.discussion.turns = append(m.discussion.turns, discussionTurn{kind: "user", text: text})

	// Check if the user targeted specific member(s) via @Role or @Provider.
	lower := strings.ToLower(text)
	var targets []discussionMember
	for _, mem := range m.discussion.members {
		roleMatch := mem.role != "" && strings.Contains(lower, "@"+strings.ToLower(mem.role))
		provMatch := strings.Contains(lower, "@"+strings.ToLower(providerName(mem.provider))) ||
			strings.Contains(lower, "@"+strings.ToLower(string(mem.provider)))
		if roleMatch || provMatch {
			targets = append(targets, mem)
		}
	}
	if len(targets) == 0 {
		targets = m.discussion.members
	}
	for _, mem := range targets {
		nextIdx := m.agentReplyCount(mem.sessionID)
		m.discussion.turns = append(m.discussion.turns, discussionTurn{
			kind:      "agent",
			round:     m.discussion.round,
			label:     mem.displayName(),
			provider:  mem.provider,
			sessionID: mem.sessionID,
			itemIndex: nextIdx,
		})
		sid := mem.sessionID
		prompt := "User interjection in the read-only group discussion:\n" + text
		if m.post == nil {
			_ = m.core.Send(sid, prompt)
		} else {
			core := m.core
			m.background(func() { _ = core.Send(sid, prompt) })
		}
	}
	m.Refresh()
}

func (m *Model) runDiscussionSummary() {
	mod, ok := m.discussionModerator()
	if !ok || mod.sessionID == "" || m.discussionAnyBusy() {
		return
	}
	latest := m.latestMemberOutputs()
	var b strings.Builder
	b.WriteString("As the Moderator of this read-only multi-agent discussion, synthesize a clear, actionable **Discussion Summary**.\n")
	b.WriteString("Include:\n1. **Consensus & Final Decision**\n2. **Key Trade-offs Resolved**\n3. **Concrete Implementation Steps** (ready to hand off to an execution agent)\n\n")
	b.WriteString("Original Topic:\n" + m.discussion.topic + "\n\nPanelist Positions:\n\n")
	for _, mem := range m.discussion.members {
		if txt := latest[mem.id]; txt != "" {
			fmt.Fprintf(&b, "### %s\n%s\n\n", mem.displayName(), txt)
		}
	}
	m.discussion.summaryReady = true
	m.discussion.summaryID = mod.sessionID
	m.discussion.summaryIdx = m.agentReplyCount(mod.sessionID)
	prompt := b.String()
	sid := mod.sessionID
	if m.post == nil {
		_ = m.core.Send(sid, prompt)
	} else {
		core := m.core
		m.background(func() { _ = core.Send(sid, prompt) })
	}
	m.Refresh()
}

func (m *Model) createTaskFromDiscussion(summary string) {
	prompt := fmt.Sprintf("Implement the agreed plan from our multi-agent discussion:\n\nTopic: %s\n\n%s",
		strings.TrimSpace(m.discussion.topic), strings.TrimSpace(summary))
	cwd := m.discussion.cwd
	m.discussion.open = false
	m.OpenNewSessionDraft(cwd, prompt)
	m.toast(feedback.ToastProps{Title: locales.DiscussionCreateTaskToast(), Type: feedback.ToastSuccess})
}
