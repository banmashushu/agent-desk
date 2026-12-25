package view

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/todos"
	"agent-desk/locales"
)

// OpenTodosPasteModal opens the paste-chat-to-todo extraction modal.
func (m *Model) OpenTodosPasteModal() {
	m.todos.pasteOpen = true
}

// OpenTodosSlackSettings opens the Claude Slack MCP sync settings modal.
func (m *Model) OpenTodosSlackSettings() {
	if len(m.mcpMgr.authStatus[agent.Claude]) == 0 {
		m.reloadMCPAuthStatus(agent.Claude)
	}
	cfg := m.todoStore().SlackConfig()
	m.todos.slackCfgDraft = cfg
	m.todos.slackLookbackStr = strconv.Itoa(cfg.EffectiveLookbackHours())
	m.todos.slackCfgOpen = true
}

func (m *Model) todosPasteModal(c *ui.Context, tk *theme.Tokens) {
	if !m.todos.pasteOpen {
		closedDialog(c, &m.todos.pasteOpen)
		return
	}
	width, height := m.todos.pasteBox.resolve(c, 680, 420)
	feedback.Modal(c.Key(todosKey("paste-modal")), &m.todos.pasteOpen, feedback.ModalProps{
		Title:    locales.TodosPasteModalTitle(),
		Width:    width,
		NoFooter: true,
	}, func() {
		m.todos.pasteBox.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				ui.Text(c, locales.TodosPasteModalDesc()).FontSize(12).TextColor(tk.TextDescription)
				ui.Box(c).Grow(1).Basis(0).MinHeight(0).Children(func() {
					field.TextArea(c.Key(todosKey("paste-textarea")), &m.todos.pasteText, field.TextAreaProps{
						MinRows:     8,
						MaxRows:     16,
						Placeholder: locales.TodosPastePlaceholder(),
					}).Label(locales.TodosPastePlaceholder())
				})
				ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
					if action.Button(c.Key(todosKey("paste-cancel")), locales.NewSessionCancel(), action.ButtonProps{
						Size: theme.Small,
					}).Clicked() {
						m.todos.pasteOpen = false
					}
					btnLabel := locales.TodosPasteExtractBtn()
					if m.todos.pasteExtracting {
						btnLabel = locales.TodosPasteExtracting()
					}
					if action.Button(c.Key(todosKey("paste-run")), btnLabel, action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Disabled(m.todos.pasteExtracting || strings.TrimSpace(m.todos.pasteText) == "").Clicked() {
						m.runTodoPasteExtraction()
					}
				})
			})
		})
	})
}

func (m *Model) runTodoPasteExtraction() {
	raw := strings.TrimSpace(m.todos.pasteText)
	if raw == "" || m.todos.pasteExtracting {
		return
	}
	extractFn := m.todos.pasteExtractFn
	if extractFn == nil {
		// Built-in fallback when no AI extractor callback is attached.
		src := todos.Source{
			Platform:   todos.PlatformPaste,
			RawSnippet: truncateSingleLine(raw, 280),
			MessageAt:  m.nowTime(),
		}
		added, _, err := m.todoStore().IngestDrafts([]todos.Item{{
			Title:    truncateSingleLine(firstLine(raw), 42),
			Notes:    raw,
			Category: todos.CategoryGeneral,
			Priority: todos.PriorityMedium,
			Source:   src,
		}})
		if err == nil {
			m.todos.pasteText = ""
			m.todos.pasteOpen = false
			if added > 0 {
				m.todos.tab = todosTabInbox
				m.ensureTodoSelection()
				m.toast(feedback.ToastProps{Title: locales.TodosSyncAddedToast(strconv.Itoa(added)), Type: feedback.ToastSuccess})
			}
		}
		return
	}

	m.todos.pasteExtracting = true
	finish := func(items []todos.Item, err error) {
		m.todos.pasteExtracting = false
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		if m.intakeEngine != nil && len(items) > 0 {
			m.todos.pasteText = ""
			m.todos.pasteOpen = false
			m.ingestTodoItemsViaIntakeAsync(items, func(created, merged int) {
				if created+merged > 0 {
					m.todos.tab = todosTabActive
					m.ensureTodoSelection()
					m.toast(feedback.ToastProps{Title: m.formatIntakeSyncToast(created, merged), Type: feedback.ToastSuccess})
				} else {
					m.toast(feedback.ToastProps{Title: locales.TodosSyncUpToDateToast(), Type: feedback.ToastInfo})
				}
			})
			return
		}
		added, _, ierr := m.todoStore().IngestDrafts(items)
		if ierr != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: ierr.Error(), Type: feedback.ToastError})
			return
		}
		m.todos.pasteText = ""
		m.todos.pasteOpen = false
		if added > 0 {
			m.todos.tab = todosTabInbox
			m.ensureTodoSelection()
			m.toast(feedback.ToastProps{Title: locales.TodosSyncAddedToast(strconv.Itoa(added)), Type: feedback.ToastSuccess})
		} else {
			m.toast(feedback.ToastProps{Title: locales.TodosSyncUpToDateToast(), Type: feedback.ToastInfo})
		}
	}

	if m.post == nil {
		items, err := extractFn(context.Background(), raw)
		finish(items, err)
		return
	}
	post := m.post
	m.background(func() {
		items, err := extractFn(context.Background(), raw)
		m.toMain(post, func() { finish(items, err) })
	})
}

func (m *Model) todosSlackSettingsModal(c *ui.Context, tk *theme.Tokens) {
	if !m.todos.slackCfgOpen {
		if m.todos.slackDiscoverCancel != nil {
			m.todos.slackDiscoverCancel()
			m.todos.slackDiscoverCancel = nil
			m.todos.slackDiscovering = false
		}
		closedDialog(c, &m.todos.slackCfgOpen)
		return
	}
	width, height := m.todos.slackCfgBox.resolve(c, 720, 520)
	d := &m.todos.slackCfgDraft

	feedback.Modal(c.Key(todosKey("slack-cfg-modal")), &m.todos.slackCfgOpen, feedback.ModalProps{
		Title:    locales.TodosSlackModalTitle(),
		Width:    width,
		NoFooter: true,
	}, func() {
		m.todos.slackCfgBox.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(12).Children(func() {
				ui.Scroll(c.Key(todosKey("slack-cfg-scroll"))).Grow(1).Basis(0).MinHeight(0).Gap(12).Children(func() {
					ui.Text(c, locales.TodosSlackModalDesc()).FontSize(12).TextColor(tk.TextDescription)

					connName, connStatus := m.liveSlackConnectorStatus()
					if connName != "" {
						iconCol := tk.Success
						label := locales.TodosSlackConnectorConnected(connName + " (" + locales.ConnectorsConnected() + ")")
						if connStatus == MCPAuthNeedsAuth {
							iconCol = tk.Warning
							label = locales.TodosSlackConnectorConnected(connName + " (" + locales.ConnectorsOAuthNeedsAuth() + ")")
						}
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, lucide.Plug()).FontSize(13).TextColor(iconCol).Shrink(0)
							ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(tk.Text)
						})
					} else if m.mcpMgr.loadingAuth[agent.Claude] {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, lucide.Loader()).FontSize(13).TextColor(tk.Primary).Shrink(0)
							ui.Text(c, locales.ConnectorsOAuthChecking()).FontSize(12).TextColor(tk.TextSecondary)
						})
					}

					// Scope checkboxes.
					ui.Column(c).Gap(6).Children(func() {
						pullDMs := !d.DisableDirectMessages
						choice.Checkbox(c.Key(todosKey("sc-dms")), &pullDMs, locales.TodosSlackPullDMs(), choice.CheckboxProps{}).
							OnClick(func() {
								d.DisableDirectMessages = !pullDMs
							})
						choice.Checkbox(c.Key(todosKey("sc-mentions")), &d.IncludeMentions, locales.TodosSlackPullMentions(), choice.CheckboxProps{})
						pullSelf := !d.DisableSelfMessages
						choice.Checkbox(c.Key(todosKey("sc-self")), &pullSelf, locales.TodosSlackPullSelf(), choice.CheckboxProps{}).
							OnClick(func() {
								d.DisableSelfMessages = !pullSelf
							})
						choice.Checkbox(c.Key(todosKey("sc-saved")), &d.IncludeSaved, locales.TodosSlackPullSaved(), choice.CheckboxProps{})
						choice.Checkbox(c.Key(todosKey("sc-apps")), &d.IncludeAppMessages, locales.TodosSlackPullApps(), choice.CheckboxProps{})
					})

					// Watched channels input + 1-click channel discovery via Claude Slack MCP.
					ui.Column(c).Gap(6).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, locales.TodosSlackChannelsLabel()).Grow(1).FontSize(12).FontWeight(500).TextColor(tk.Text)
							if m.todos.slackDiscoverFn != nil {
								discLabel := locales.TodosSlackDiscoverBtn()
								if m.todos.slackDiscovering {
									discLabel = locales.TodosSlackDiscovering()
								}
								if action.Button(c.Key(todosKey("sc-discover")), discLabel, action.ButtonProps{
									Size: theme.Small,
								}).Disabled(m.todos.slackDiscovering).Shrink(0).Clicked() {
									m.discoverTodoSlackChannels()
								}
							}
						})
						field.TextArea(c.Key(todosKey("sc-channels")), &d.Channels, field.TextAreaProps{
							MinRows:     2,
							MaxRows:     5,
							Placeholder: locales.TodosSlackChannelsPlaceholder(),
						}).Label(locales.TodosSlackChannelsLabel())

						// Clickable chips for discovered Slack channels.
						if len(d.KnownChannels) > 0 {
							selectedSet := map[string]bool{}
							for _, ch := range d.ChannelList() {
								selectedSet[strings.ToLower(ch)] = true
							}
							ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
								for _, ch := range d.KnownChannels {
									chName := ch
									active := selectedSet[strings.ToLower(chName)]
									chip := ui.ButtonBase(c.Key(todosKey("sc-chip:"+chName))).Label(chName).
										Row().Height(22).Padding(0, 8).AlignItems(ui.Center).Radius(11).Cursor(ui.CursorPointer)
									if active {
										chip.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
									} else {
										chip.Background(tk.FillQuaternary).Border(1, tk.BorderSecondary)
									}
									chip.Children(func() {
										col := tk.TextSecondary
										if active {
											col = tk.PrimaryText
										}
										ui.Text(c, chName).FontSize(11).TextColor(col).SingleLine()
									})
									if chip.Clicked() {
										toggleWatchedChannel(d, chName)
									}
								}
							})
						}
					})

					// Initial lookback window.
					ui.Column(c).Gap(4).Children(func() {
						formLabel(c, tk, locales.TodosSlackLookbackLabel())
						ui.Box(c).Width(120).Children(func() {
							field.Input(c.Key(todosKey("sc-lookback")), &m.todos.slackLookbackStr, field.InputProps{
								Size:        theme.Small,
								Placeholder: "24",
							}).Label(locales.TodosSlackLookbackLabel())
						})
					})

					// Auto-sync interval pills.
					ui.Column(c).Gap(4).Children(func() {
						formLabel(c, tk, locales.TodosSlackAutoSyncLabel())
						ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
							intervals := []struct {
								mins  int
								label string
							}{
								{0, locales.TodosSlackAutoManual()},
								{15, locales.TodosSlackAuto15m()},
								{30, locales.TodosSlackAuto30m()},
								{60, locales.TodosSlackAuto60m()},
							}
							for _, opt := range intervals {
								val := opt.mins
								v := action.Default
								if d.AutoSyncMinutes == val {
									v = action.Primary
								}
								if action.Button(c.Key(todosKey("sc-auto:"+strconv.Itoa(val))), opt.label, action.ButtonProps{
									Size:    theme.Small,
									Variant: v,
								}).Clicked() {
									d.AutoSyncMinutes = val
								}
							}
						})
					})

					// Desktop due-date reminder notifications toggle.
					dueRemindersEnabled := !d.DisableDueReminders
					choice.Checkbox(c.Key(todosKey("sc-due-remind")), &dueRemindersEnabled, locales.TodosSlackDueReminders(), choice.CheckboxProps{}).
						OnClick(func() {
							d.DisableDueReminders = !dueRemindersEnabled
						})

					// Cursor reset & quick link to Connectors & MCP Hub.
					ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
						if !d.LastSyncedAt.IsZero() {
							if action.Button(c.Key(todosKey("sc-reset-cursor")), locales.TodosSlackResetCursor(), action.ButtonProps{
								Size: theme.Small,
							}).Clicked() {
								d.LastSyncedAt = time.Time{}
								m.toast(feedback.ToastProps{Title: locales.TodosSlackCursorResetToast(), Type: feedback.ToastInfo})
							}
						}
						if action.Button(c.Key(todosKey("sc-open-mcp")), locales.TodosOpenMCPHub(), action.ButtonProps{
							Size: theme.Small,
						}).Clicked() {
							m.todos.slackCfgOpen = false
							m.OpenMCPManager()
						}
					})
				})

				// Footer buttons.
				ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
					if action.Button(c.Key(todosKey("sc-cancel")), locales.NewSessionCancel(), action.ButtonProps{
						Size: theme.Small,
					}).Clicked() {
						m.todos.slackCfgOpen = false
					}
					if action.Button(c.Key(todosKey("sc-save")), locales.TodosSlackSaveSettings(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Clicked() {
						if hrs, err := strconv.Atoi(strings.TrimSpace(m.todos.slackLookbackStr)); err == nil && hrs > 0 {
							d.LookbackHours = hrs
						}
						// Explicitly write back zeroed LastSyncedAt if user clicked reset.
						cur := m.todoStore().SlackConfig()
						if d.LastSyncedAt.IsZero() && !cur.LastSyncedAt.IsZero() {
							_ = m.todoStore().RecordSlackSync(time.Time{}, d.LastConnector)
						}
						if err := m.todoStore().SaveSlackConfig(*d); err == nil {
							// If user intentionally reset LastSyncedAt, ensure it stays zeroed.
							if d.LastSyncedAt.IsZero() {
								m.resetTodoSlackCursor()
							}
							m.todos.slackCfgOpen = false
							m.toast(feedback.ToastProps{Title: locales.TodosSlackSavedToast(), Type: feedback.ToastSuccess})
						}
					}
				})
			})
		})
	})
}

func (m *Model) resetTodoSlackCursor() {
	// Direct clear of LastSyncedAt via SaveSlackConfig helper method on Store.
	m.todoStore().ClearSlackCursor()
}

func (m *Model) discoverTodoSlackChannels() {
	if m.todos.slackDiscovering || m.todos.slackDiscoverFn == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.todos.slackDiscovering = true
	m.todos.slackDiscoverCancel = cancel
	discFn := m.todos.slackDiscoverFn
	model := m.todos.slackCfgDraft.Model

	apply := func(channels []string, connector string, err error) {
		m.todos.slackDiscovering = false
		m.todos.slackDiscoverCancel = nil
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			m.toast(feedback.ToastProps{Title: locales.TodosSyncFailedToast(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		if connector != "" {
			m.todos.slackCfgDraft.LastConnector = connector
		}
		if len(channels) > 0 {
			_ = m.todoStore().SetKnownChannels(channels)
			m.todos.slackCfgDraft.KnownChannels = m.todoStore().SlackConfig().KnownChannels
		}
		m.toast(feedback.ToastProps{
			Title: locales.TodosSlackDiscoveredToast(strconv.Itoa(len(channels))),
			Type:  feedback.ToastSuccess,
		})
	}

	if m.post == nil {
		chs, conn, err := discFn(ctx, model)
		apply(chs, conn, err)
		return
	}
	post := m.post
	m.background(func() {
		chs, conn, err := discFn(ctx, model)
		m.toMain(post, func() { apply(chs, conn, err) })
	})
}

func toggleWatchedChannel(cfg *todos.SlackSyncConfig, chName string) {
	cur := cfg.ChannelList()
	target := strings.ToLower(strings.TrimSpace(chName))
	idx := slices.IndexFunc(cur, func(s string) bool {
		return strings.ToLower(s) == target
	})
	if idx >= 0 {
		cur = slices.Delete(cur, idx, idx+1)
	} else {
		cur = append(cur, chName)
	}
	cfg.Channels = strings.Join(cur, ", ")
}
