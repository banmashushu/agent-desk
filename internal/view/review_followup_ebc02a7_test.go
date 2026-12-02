package view

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// The HTTP transport is a fixture. No request is sent off the machine.
func boundaryUpdateAPI(t *testing.T, handle func(*http.Request) (int, string, http.Header)) {
	t.Helper()
	original := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: review03Transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return nil, fmt.Errorf("unexpected fixture request %s", req.URL.Host)
		}
		status, body, headers := handle(req)
		return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = original })
}
func TestHandoffStableInstallationDoesNotOfferRCRelease(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	const tag = "v0.4.0-rc.1"
	boundaryUpdateAPI(t, func(req *http.Request) (int, string, http.Header) {
		if strings.HasSuffix(req.URL.Path, "/releases/latest") {
			return 200, `{"tag_name":"v0.4.0-rc.1","html_url":"https://github.com/banmashushu/agent-desk/releases/tag/v0.4.0-rc.1","prerelease":false}`, nil
		}
		return 200, `[]`, nil
	})
	rig, _ := review03Check(t, t.TempDir())
	t.Logf("stable v0.3.0; newer published tag %s; displayed update=%v version=%s button=%s", tag, rig.m.updateCheck.hasUpdate, rig.m.updateCheck.latest, rig.m.updateCheck.releaseURL)
	if rig.m.updateCheck.hasUpdate && rig.m.updateCheck.latest == tag {
		t.Fatal("stable installation is offered a release candidate")
	}
}
func TestHandoffTagFallbackReadsTheNextPage(t *testing.T) {
	t.Setenv("AGENT_DESK_RELEASE_REPO", official03)
	var requests []string
	boundaryUpdateAPI(t, func(req *http.Request) (int, string, http.Header) {
		requests = append(requests, req.URL.RequestURI())
		if strings.HasSuffix(req.URL.Path, "/releases/latest") {
			return 404, `{}`, nil
		}
		if !strings.HasSuffix(req.URL.Path, "/tags") {
			return 404, `{}`, nil
		}
		if req.URL.Query().Get("page") == "2" {
			return 200, `[{"name":"v0.4.0"}]`, nil
		}
		first := make([]map[string]string, 100)
		for i := range first {
			first[i] = map[string]string{"name": fmt.Sprintf("v0.5.0-rc.%d", 100-i)}
		}
		data, _ := json.Marshal(first)
		h := make(http.Header)
		h.Set("Link", `<https://api.github.com/repos/banmashushu/agent-desk/tags?per_page=100&page=2>; rel="next"`)
		return 200, string(data), h
	})
	rig, _ := review03Check(t, t.TempDir())
	t.Logf("one hundred newer RC tags; the next page holds v0.4.0; calls=%v update=%v latest=%s", requests, rig.m.updateCheck.hasUpdate, rig.m.updateCheck.latest)
	if !rig.m.updateCheck.hasUpdate || rig.m.updateCheck.latest != "v0.4.0" {
		t.Fatal("a stable update on the second API page was lost")
	}
}

func TestHandoffNewSearchWhileEarlierRestoreIsFinishing(t *testing.T) {
	for _, settings := range []bool{false, true} {
		t.Run(fmt.Sprintf("open_settings_%v", settings), func(t *testing.T) {
			c := reviewStore(t, reviewSeed{id: "other", title: "Current unrelated"}, reviewSeed{id: "new", title: "New search choice", items: []agent.Item{{ID: "n", Kind: agent.ItemUser, Text: "second-query"}}}, reviewSeed{id: "old", title: "Old archive", archived: true, items: []agent.Item{{ID: "o", Kind: agent.ItemUser, Text: "first-query"}}})
			m := NewModel(c)
			m.UseSettings(*newSettingsRig(t).m.settings.hooks)
			tt := newTester(t, m)
			m.OpenSession("other")
			tt.Frame()
			reviewSearch(t, m, tt, "first-query")
			var jobs []func()
			m.post = func(f func()) { f() }
			m.background = func(f func()) { jobs = append(jobs, f) }
			reviewClick(t, tt, "Old archive")
			if len(jobs) != 1 {
				t.Fatalf("missing archive restore (%d pending)", len(jobs))
			}
			old := jobs[0]
			m.background = func(f func()) { f() }
			if settings {
				m.OpenSettings()
				tt.Frame()
				if !m.settingsOpen {
					t.Fatal("fixture could not open settings")
				}
			} else {
				reviewClick(t, tt, locales.GlobalSearchOpen())
				m.globalSearch.query = ""
				tt.Frame()
				tt.Type("second-query")
				tt.Frame()
				if !m.globalSearch.open || m.globalSearch.query != "second-query" {
					t.Fatal("fixture did not open second search")
				}
			}
			old()
			tt.Frame()
			t.Logf("selected=%q, global search=%v query=%q, settings=%v, find=%q, archived count=%d", m.selected, m.globalSearch.open, m.globalSearch.query, m.settingsOpen, m.findQuery, len(c.ArchivedSessions()))
			if m.selected != "other" || (settings && !m.settingsOpen) || (!settings && m.findQuery == "first-query") {
				t.Fatal("an older restore replaced the user's current navigation")
			}
		})
	}
}
func TestHandoffFoldedToolGroupURLChangesWithUpdatedResult(t *testing.T) {
	for _, newID := range []bool{false, true} {
		t.Run(fmt.Sprintf("new_id_%v", newID), func(t *testing.T) {
			const first, second = "http://localhost:5173/", "http://localhost:4173/"
			m := NewModel(newFakeCore())
			s := agent.Snapshot{ID: "local", Status: agent.StatusDone, Items: []agent.Item{
				{ID: "first", Kind: agent.ItemTool, Title: "check", Text: "checking"},
				{ID: "dev", Kind: agent.ItemTool, Title: "preview", Text: "served at " + first},
				{ID: "report", Kind: agent.ItemTool, Title: "report", Text: "ready"},
			}}
			tt := ui.NewTester(func(c *ui.Context) { m.transcriptView(c, theme.TokensOf(c), s) }, 960, 600)
			tt.Frame()
			if _, shown := tt.Find(first); !shown {
				t.Fatal("old URL chip missing in initial frame")
			}
			fresh := append([]agent.Item(nil), s.Items...)
			if newID {
				fresh[1].ID = "dev-retry"
			}
			fresh[1].Text = "served at " + second
			s.Items = fresh
			tt.Frame()
			tt.Frame()
			_, oldVisible := tt.Find(first)
			_, newVisible := tt.Find(second)
			t.Logf("old URL shown=%v current URL shown=%v next tool ID=%s", oldVisible, newVisible, fresh[1].ID)
			if oldVisible || !newVisible {
				t.Fatal("the folded tool group still opens its previous preview URL")
			}
		})
	}
}
