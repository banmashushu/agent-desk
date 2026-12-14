package codex

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestWebSearchTitleFallbacksAndResults(t *testing.T) {
	cases := []struct {
		name      string
		js        string
		wantTitle string
		wantText  string
	}{
		{
			name:      "direct query wins",
			js:        `{"type":"webSearch","id":"ws1","query":"go 1.24","action":{"type":"search","query":"fallback"}}`,
			wantTitle: "go 1.24",
		},
		{
			name:      "action query fallback",
			js:        `{"type":"webSearch","id":"ws2","query":"","action":{"type":"search","query":"codex protocol v2"}}`,
			wantTitle: "codex protocol v2",
		},
		{
			name:      "action queries joined fallback",
			js:        `{"type":"webSearch","id":"ws3","query":"","action":{"type":"search","queries":["first query","second query"]}}`,
			wantTitle: "first query, second query",
		},
		{
			name:      "action url fallback",
			js:        `{"type":"webSearch","id":"ws4","query":"","action":{"type":"openPage","url":"https://go.dev/doc"}}`,
			wantTitle: "https://go.dev/doc",
		},
		{
			name:      "action pattern fallback",
			js:        `{"type":"webSearch","id":"ws5","query":"","action":{"type":"findInPage","pattern":"func main"}}`,
			wantTitle: "func main",
		},
		{
			name:      "default title when empty",
			js:        `{"type":"webSearch","id":"ws6","query":"","action":{"type":"other"}}`,
			wantTitle: "Web search",
		},
		{
			name: "results formatted with title url domain and snippet",
			js: `{"type":"webSearch","id":"ws7","query":"go spec","results":[
				{"title":"The Go Programming Language","url":"https://go.dev","domain":"go.dev","snippet":"Build simple, secure, scalable systems."},
				{"title":"Go Blog","domain":"go.dev/blog","snippet":"Official announcements."}
			]}`,
			wantTitle: "go spec",
			wantText:  "The Go Programming Language — https://go.dev\nBuild simple, secure, scalable systems.\n\nGo Blog — go.dev/blog\nOfficial announcements.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			it, ok := item(t, tc.js)
			if !ok || it.Kind != agent.ItemTool {
				t.Fatalf("item = (%+v, %v)", it, ok)
			}
			if it.Title != tc.wantTitle {
				t.Errorf("Title = %q, want %q", it.Title, tc.wantTitle)
			}
			if it.Text != tc.wantText {
				t.Errorf("Text = %q, want %q", it.Text, tc.wantText)
			}
		})
	}
}

func TestMCPToolCallArgumentsAndContentExtraction(t *testing.T) {
	bigBase64 := strings.Repeat("A", 128<<10)

	t.Run("concise argument appended to title", func(t *testing.T) {
		js := `{"type":"mcpToolCall","id":"m1","server":"docs","tool":"fetch","status":"completed","arguments":{"url":"https://example.com/guide"},"result":{"content":[{"type":"text","text":"Guide contents"}]}}`
		it, ok := item(t, js)
		if !ok || it.Title != "docs.fetch — https://example.com/guide" || it.Text != "Guide contents" || it.Failed {
			t.Fatalf("got %+v (ok=%v)", it, ok)
		}
	})

	t.Run("image base64 replaced with placeholder", func(t *testing.T) {
		js := `{"type":"mcpToolCall","id":"m2","server":"browser","tool":"screenshot","status":"completed","arguments":{"title":"Homepage"},"result":{"content":[{"type":"text","text":"Captured viewport"},{"type":"image","mimeType":"image/png","data":"` + bigBase64 + `"},{"type":"image","data":"` + bigBase64 + `"}]}}`
		it, ok := item(t, js)
		if !ok {
			t.Fatal("expected item")
		}
		if it.Title != "browser.screenshot — Homepage" {
			t.Errorf("Title = %q", it.Title)
		}
		want := "Captured viewport\n\n[image: image/png]\n\n[image]"
		if it.Text != want {
			t.Errorf("Text = %q, want %q", it.Text, want)
		}
		if strings.Contains(it.Text, "AAAA") {
			t.Error("base64 data leaked into tool text")
		}
	})

	t.Run("structuredContent fallback and error status preserved", func(t *testing.T) {
		js := `{"type":"mcpToolCall","id":"m3","server":"db","tool":"query","status":"failed","arguments":{"query":"SELECT 1"},"result":{"content":[],"structuredContent":{"rows":0,"error":"timeout"}}}`
		it, ok := item(t, js)
		if !ok || it.Title != "db.query — SELECT 1" || it.Text != `{"rows":0,"error":"timeout"}` || !it.Failed {
			t.Fatalf("got %+v (ok=%v)", it, ok)
		}
	})

	t.Run("non-MCP raw JSON fallback preserved", func(t *testing.T) {
		js := `{"type":"mcpToolCall","id":"m4","server":"gh","tool":"search","status":"completed","result":{"n":1}}`
		it, ok := item(t, js)
		if !ok || it.Title != "gh.search" || it.Text != `{"n":1}` || it.Failed {
			t.Fatalf("got %+v (ok=%v)", it, ok)
		}
	})
}

func TestDynamicToolCallNamespaceAndContentItems(t *testing.T) {
	t.Run("namespace and contentItems", func(t *testing.T) {
		js := `{"type":"dynamicToolCall","id":"d1","namespace":"calendar","tool":"events","arguments":{"query":"standup"},"status":"completed","success":true,"contentItems":[{"type":"inputText","text":"10:00 Standup"},{"type":"inputImage","imageUrl":"data:image/png;base64,AAAA"},{"type":"inputAudio","audioUrl":"data:audio/wav;base64,BBBB"}]}`
		it, ok := item(t, js)
		if !ok || it.Kind != agent.ItemTool {
			t.Fatalf("item = (%+v, %v)", it, ok)
		}
		if it.Title != "calendar.events — standup" {
			t.Errorf("Title = %q", it.Title)
		}
		want := "10:00 Standup\n\n[image]\n\n[audio]"
		if it.Text != want || it.Failed {
			t.Errorf("Text = %q (failed=%v), want %q", it.Text, it.Failed, want)
		}
	})

	t.Run("falls back to toolResult when contentItems empty", func(t *testing.T) {
		js := `{"type":"dynamicToolCall","id":"d2","namespace":"fs","tool":"read","status":"completed","success":false,"result":{"content":[{"type":"text","text":"permission denied"}]}}`
		it, ok := item(t, js)
		if !ok || it.Title != "fs.read" || it.Text != "permission denied" || !it.Failed {
			t.Fatalf("got %+v (ok=%v)", it, ok)
		}
	})
}

func TestMissingV2ThreadItemTypes(t *testing.T) {
	t.Run("imageView strips and unescapes file URL", func(t *testing.T) {
		it, ok := item(t, `{"type":"imageView","id":"iv1","path":"file:///tmp/my%20shots/screen%201.png"}`)
		if !ok || it.Kind != agent.ItemTool || it.Title != "View image: screen 1.png" || it.Text != "/tmp/my shots/screen 1.png" {
			t.Fatalf("imageView = (%+v, %v)", it, ok)
		}
		it2, ok2 := item(t, `{"type":"imageView","id":"iv2","path":"/repo/assets/logo.png"}`)
		if !ok2 || it2.Title != "View image: logo.png" || it2.Text != "/repo/assets/logo.png" {
			t.Fatalf("imageView plain = (%+v, %v)", it2, ok2)
		}
	})

	t.Run("imageGeneration success and failure", func(t *testing.T) {
		it, ok := item(t, `{"type":"imageGeneration","id":"ig1","status":"completed","revisedPrompt":"A crisp mountain sunrise","savedPath":"/tmp/sunrise.png","result":"iVBORw0KGgoBase64ShouldNotAppear"}`)
		if !ok || it.Kind != agent.ItemTool || it.Title != "Generate image" || it.Failed {
			t.Fatalf("imageGeneration = (%+v, %v)", it, ok)
		}
		if !strings.Contains(it.Text, "Status: completed") || !strings.Contains(it.Text, "Saved: /tmp/sunrise.png") || !strings.Contains(it.Text, "Prompt: A crisp mountain sunrise") {
			t.Errorf("unexpected text: %q", it.Text)
		}
		if strings.Contains(it.Text, "iVBORw0KGgo") {
			t.Error("inline image result leaked into text")
		}

		failIt, ok := item(t, `{"type":"imageGeneration","id":"ig2","status":"failed","failure":{"type":"usageLimitExceeded","limitId":"image_gen"}}`)
		if !ok || !failIt.Failed || failIt.Title != "Generate image" || !strings.Contains(failIt.Text, "usage limit exceeded (image_gen)") {
			t.Fatalf("failed imageGeneration = (%+v, %v)", failIt, ok)
		}
	})

	t.Run("enteredReviewMode and exitedReviewMode", func(t *testing.T) {
		in, ok := item(t, `{"type":"enteredReviewMode","id":"rv1","review":"Uncommitted changes"}`)
		if !ok || in.Kind != agent.ItemTool || in.Title != "Entered review: Uncommitted changes" || in.Text != "Uncommitted changes" {
			t.Fatalf("enteredReviewMode = (%+v, %v)", in, ok)
		}
		out, ok := item(t, `{"type":"exitedReviewMode","id":"rv2","review":"Found 1 bug\nLine 42 nil deref"}`)
		if !ok || out.Kind != agent.ItemTool || out.Title != "Exited review: Found 1 bug" || out.Text != "Found 1 bug\nLine 42 nil deref" {
			t.Fatalf("exitedReviewMode = (%+v, %v)", out, ok)
		}
	})

	t.Run("functionCallOutput string and content array", func(t *testing.T) {
		sIt, ok := item(t, `{"type":"functionCallOutput","id":"fc1","namespace":"git","name":"status","output":"clean"}`)
		if !ok || sIt.Kind != agent.ItemTool || sIt.Title != "git.status" || sIt.Text != "clean" {
			t.Fatalf("functionCallOutput string = (%+v, %v)", sIt, ok)
		}
		aIt, ok := item(t, `{"type":"functionCallOutput","id":"fc2","name":"inspect","output":[{"type":"input_text","text":"details"},{"type":"input_image","image_url":"data:image/png;base64,AAA"},{"type":"input_audio","audio_url":"data:audio/wav;base64,BBB"}]}`)
		if !ok || aIt.Title != "inspect" || aIt.Text != "details\n\n[image]\n\n[audio]" {
			t.Fatalf("functionCallOutput array = (%+v, %v)", aIt, ok)
		}
	})

	t.Run("sleep formats duration concisely", func(t *testing.T) {
		cases := []struct {
			ms   string
			want string
		}{
			{"500", "Wait 500ms"},
			{"5000", "Wait 5s"},
			{"60000", "Wait 1m"},
			{"90000", "Wait 1m30s"},
		}
		for _, tc := range cases {
			it, ok := item(t, `{"type":"sleep","id":"sl","durationMs":`+tc.ms+`}`)
			if !ok || it.Kind != agent.ItemTool || it.Title != tc.want {
				t.Errorf("sleep %s -> (%+v, %v), want %q", tc.ms, it, ok, tc.want)
			}
		}
	})
}

func TestHistoryUserMessageMediaMentionsAndSkills(t *testing.T) {
	c, server := newClientPair(t, Options{})
	d := driverFor(c)
	type result struct {
		history agent.SessionHistory
		err     error
	}
	done := make(chan result, 1)
	go func() {
		h, err := d.LoadExternalHistory(testCtx(t), agent.ExternalSession{ProviderID: "media", Cwd: "/repo"})
		done <- result{h, err}
	}()
	response := `{"thread":{"turns":[{"items":[
		{"type":"userMessage","id":"u-img","content":[{"type":"localImage","path":"/tmp/shot.png"},{"type":"localAudio","path":"file:///tmp/clip%201.wav"}]},
		{"type":"userMessage","id":"u-rich","content":[
			{"type":"text","text":"check this"},
			{"type":"image","url":"https://example.com/a.png"},
			{"type":"mention","name":"main.go","path":"/repo/main.go"},
			{"type":"skill","name":"review","path":"/skills/review/SKILL.md"},
			{"type":"localImage","path":"/tmp/b.png"}
		]},
		{"type":"userMessage","id":"u-dedup","content":[
			{"type":"mention","name":"main.go","path":"/repo/main.go"},
			{"type":"skill","name":"review","path":"/skills/review/SKILL.md"},
			{"type":"text","text":"run $review on @main.go"}
		]},
		{"type":"userMessage","id":"u-empty","content":[{"type":"text","text":"   "}]}
	]}]}}`
	server.reply(server.expect("thread/read"), strings.ReplaceAll(response, "\n", ""))
	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	items := res.history.Items
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3: %+v", len(items), items)
	}

	// Image/audio-only turn is preserved with Files populated and does not shift legacy IDs.
	if items[0].Kind != agent.ItemUser || items[0].ID != "cx-extra-0-0" || items[0].Text != "" ||
		!reflect.DeepEqual(items[0].Files, []string{"/tmp/shot.png", "/tmp/clip 1.wav"}) {
		t.Fatalf("items[0] = %+v", items[0])
	}

	// Rich turn keeps legacy ID, Files, [image: url], @mention, and $skill.
	wantRich := "check this\n[image: https://example.com/a.png]\n@main.go\n$review"
	if items[1].ID != "cx-u-1" || items[1].Text != wantRich || !reflect.DeepEqual(items[1].Files, []string{"/tmp/b.png"}) {
		t.Fatalf("items[1] = %+v, want text %q", items[1], wantRich)
	}

	// Deduplicated mention/skill already in text.
	if items[2].ID != "cx-u-2" || items[2].Text != "run $review on @main.go" {
		t.Fatalf("items[2] = %+v", items[2])
	}
}

func TestFileChangePatchUpdatedAndApprovalFallback(t *testing.T) {
	th, s, rec := openThread(t)
	defer th.Close()

	// Item starts without changes yet.
	s.notify("item/started", `{"threadId":"`+tid+`","item":{"type":"fileChange","id":"fc-1","status":"inProgress","changes":[]}}`)
	rec.next(t, is[agent.ItemStarted])

	// If approval arrives while started.Title is empty, grantRoot must not be erased.
	var p approvalParams
	if err := json.Unmarshal([]byte(`{"grantRoot":"/repo/out"}`), &p); err != nil {
		t.Fatal(err)
	}
	emptyStarted := agent.Item{ID: "fc-1", Kind: agent.ItemTool, Title: "", Text: "+added line"}
	a := newApproval(agent.ApprovalFileChange, p, "a1", &emptyStarted)
	if a.Title != "/repo/out" || a.Detail != "+added line" {
		t.Fatalf("approval with empty started title = %+v", a)
	}

	// Patch update fills in path and diff and emits an inflight item update.
	s.notify("item/fileChange/patchUpdated", `{"threadId":"`+tid+`","turnId":"t1","itemId":"fc-1","changes":[{"path":"/repo/foo.go","diff":"+hello\n"}]}`)
	updated := rec.next(t, is[agent.ItemStarted]).(agent.ItemStarted).Item
	if updated.ID != "fc-1" || updated.Title != "foo.go" || updated.Text != "+hello\n" {
		t.Fatalf("patchUpdated item = %+v", updated)
	}

	// Approval request now sees the updated title and diff in Detail.
	s.send(`{"id":71,"method":"item/fileChange/requestApproval","params":{"threadId":"` + tid + `","turnId":"t1","itemId":"fc-1","grantRoot":"/repo"}}`)
	req := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if req.Kind != agent.ApprovalFileChange || req.Title != "foo.go" || req.Detail != "+hello\n" {
		t.Fatalf("fileChange approval = %+v", req)
	}
	if err := th.Respond(req.ID, agent.Allow); err != nil {
		t.Fatal(err)
	}
	s.answer(t, "71")
}

func TestRequestUserInputNonBlockingEmitsItemImmediately(t *testing.T) {
	th, s, rec := openThread(t)
	defer th.Close()

	s.send(`{"id":81,"method":"item/tool/requestUserInput","params":{"threadId":"` + tid + `","turnId":"t1","itemId":"q-item-1","isBlocking":false,"questions":[{"id":"env","header":"Environment","question":"Which environment?","isOther":true,"options":[{"label":"Staging"},{"label":"Prod"}]}]}}`)

	// Server receives immediate empty answers response without blocking.
	resp := s.answer(t, "81")
	res := resp["result"].(map[string]any)
	if len(res["answers"].(map[string]any)) != 0 {
		t.Fatalf("non-blocking response = %v", resp)
	}

	// Client emits an ItemCompleted ItemAgent with structured Questions (no ApprovalRequested).
	done := rec.next(t, is[agent.ItemCompleted]).(agent.ItemCompleted).Item
	if done.Kind != agent.ItemAgent || done.ID != "q-item-1" || len(done.Questions) != 1 || done.Questions[0].ID != "env" {
		t.Fatalf("non-blocking item = %+v", done)
	}
	if done.Title != "Environment" || !strings.Contains(done.Text, "Which environment?") {
		t.Fatalf("non-blocking title/text = %q / %q", done.Title, done.Text)
	}
	for _, ev := range rec.all() {
		if _, ok := ev.(agent.ApprovalRequested); ok {
			t.Fatalf("non-blocking question must not emit ApprovalRequested: %+v", ev)
		}
	}

	// Omitted isBlocking preserves blocking behavior.
	s.send(`{"id":82,"method":"item/tool/requestUserInput","params":{"threadId":"` + tid + `","turnId":"t1","itemId":"q-item-2","questions":[{"id":"ok","question":"Continue?"}]}}`)
	req := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if req.Kind != agent.ApprovalQuestion {
		t.Fatalf("expected blocking question approval: %+v", req)
	}
	if err := th.Answer(req.ID, map[string][]string{"ok": {"Yes"}}); err != nil {
		t.Fatal(err)
	}
	s.answer(t, "82")
}

func TestV2NotificationsModelReroutedWarningsProgressStatusAndClosed(t *testing.T) {
	th, s, rec := openThread(t)

	// Start a turn and an MCP tool call.
	s.notify("turn/started", `{"threadId":"`+tid+`","turn":{"id":"t1"}}`)
	rec.next(t, is[agent.TurnStarted])

	s.notify("item/started", `{"threadId":"`+tid+`","item":{"type":"mcpToolCall","id":"mcp-1","server":"docs","tool":"search","status":"inProgress"}}`)
	rec.next(t, is[agent.ItemStarted])

	// item/mcpToolCall/progress updates inflight tool text.
	s.notify("item/mcpToolCall/progress", `{"threadId":"`+tid+`","turnId":"t1","itemId":"mcp-1","message":"Indexing 50%"}`)
	prog1 := rec.next(t, is[agent.ItemStarted]).(agent.ItemStarted).Item
	if prog1.ID != "mcp-1" || prog1.Title != "docs.search" || prog1.Text != "Indexing 50%" {
		t.Fatalf("progress 1 = %+v", prog1)
	}
	s.notify("item/mcpToolCall/progress", `{"threadId":"`+tid+`","turnId":"t1","itemId":"mcp-1","message":"Indexing 100%"}`)
	prog2 := rec.next(t, is[agent.ItemStarted]).(agent.ItemStarted).Item
	if prog2.Text != "Indexing 50%\nIndexing 100%" {
		t.Fatalf("progress 2 = %+v", prog2)
	}

	// model/rerouted updates activeModel and emits SessionStarted with the new model.
	s.notify("model/rerouted", `{"threadId":"`+tid+`","turnId":"t1","fromModel":"m1","toModel":"m2-fast","reason":"highRiskCyberActivity"}`)
	rerouted := rec.next(t, is[agent.SessionStarted]).(agent.SessionStarted)
	if rerouted.ProviderID != tid || rerouted.Model != "m2-fast" {
		t.Fatalf("rerouted event = %+v", rerouted)
	}
	th.mu.Lock()
	gotActiveModel := th.activeModel
	th.mu.Unlock()
	if gotActiveModel != "m2-fast" {
		t.Fatalf("activeModel = %q, want m2-fast", gotActiveModel)
	}

	// Routine Guardian auto-approval audit messages are silently suppressed, while
	// real warnings (thread-scoped or threadless) and guardian warnings emit Notice{Warning: true}.
	s.notify("guardianWarning", `{"threadId":"`+tid+`","message":"Automatic approval review approved (risk: low, authorization: high): read-only local HTML verification"}`)
	s.notify("warning", `{"threadId":"`+tid+`","message":"Approved using a current low-risk async score."}`)
	s.notify("warning", `{"threadId":"`+tid+`","message":"Approaching context limit"}`)
	if n := rec.next(t, is[agent.Notice]).(agent.Notice); n.Message != "Approaching context limit" || n.Retrying || !n.Warning {
		t.Fatalf("warning notice = %+v", n)
	}
	s.notify("warning", `{"threadId":null,"message":"Global server warning"}`)
	if n := rec.next(t, is[agent.Notice]).(agent.Notice); n.Message != "Global server warning" || !n.Warning {
		t.Fatalf("global warning notice = %+v", n)
	}
	s.notify("guardianWarning", `{"threadId":"`+tid+`","message":"Guardian flagged command"}`)
	if n := rec.next(t, is[agent.Notice]).(agent.Notice); n.Message != "Guardian flagged command" || !n.Warning {
		t.Fatalf("guardianWarning notice = %+v", n)
	}

	// thread/status/changed with systemError while a turn is active ends the turn as failed and clears turnID.
	s.notify("thread/status/changed", `{"threadId":"`+tid+`","status":{"type":"systemError"}}`)
	ended := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded)
	if ended.Status != agent.StatusFailed {
		t.Fatalf("systemError turn ended = %+v", ended)
	}
	th.mu.Lock()
	gotTurnID := th.turnID
	th.mu.Unlock()
	if gotTurnID != "" {
		t.Fatalf("turnID not cleared: %q", gotTurnID)
	}

	// A second systemError when idle should not emit another TurnEnded.
	s.notify("thread/status/changed", `{"threadId":"`+tid+`","status":{"type":"systemError"}}`)

	// thread/closed shuts the thread and emits Disconnected.
	s.notify("thread/closed", `{"threadId":"`+tid+`"}`)
	disc := rec.next(t, is[agent.Disconnected]).(agent.Disconnected)
	if !errors.Is(disc.Err, agent.ErrClosed) {
		t.Fatalf("thread/closed disconnected err = %v", disc.Err)
	}
	if err := th.Send(testCtx(t), "after close"); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("Send after thread/closed = %v, want ErrClosed", err)
	}
	// Verify no extra TurnEnded was emitted between the first systemError and thread/closed.
	turnEnds := 0
	for _, ev := range rec.all() {
		if _, ok := ev.(agent.TurnEnded); ok {
			turnEnds++
		}
	}
	if turnEnds != 1 {
		t.Fatalf("got %d TurnEnded events, want 1", turnEnds)
	}
}
