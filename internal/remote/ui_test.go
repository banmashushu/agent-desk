package remote

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func TestHandleUISecurityHeadersAndCSPNonce(t *testing.T) {
	b := NewBridge(nil, nil)

	getUI := func() (*httptest.ResponseRecorder, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		b.handleUI(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		re := regexp.MustCompile(`script-src 'nonce-([A-Za-z0-9+/=]+)'`)
		m := re.FindStringSubmatch(csp)
		if len(m) != 2 {
			t.Fatalf("CSP missing nonce script-src: %q", csp)
		}
		nonce := m[1]
		raw, err := base64.StdEncoding.DecodeString(nonce)
		if err != nil || len(raw) < 16 {
			t.Fatalf("invalid base64 nonce %q: err=%v len=%d", nonce, err, len(raw))
		}
		wantCSP := "default-src 'self'; script-src 'nonce-" + nonce + "'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"
		if csp != wantCSP {
			t.Fatalf("Content-Security-Policy =\n  %q\nwant:\n  %q", csp, wantCSP)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `<script nonce="`+nonce+`">`) {
			t.Fatalf("body missing matching <script nonce=%q>", nonce)
		}
		if strings.Contains(body, mobileUINoncePlaceholder) {
			t.Fatalf("body still contains raw nonce placeholder")
		}
		if strings.Contains(body, "<script>") {
			t.Fatalf("body contains bare <script> without nonce")
		}
		return rec, nonce
	}

	_, nonce1 := getUI()
	_, nonce2 := getUI()
	if nonce1 == nonce2 {
		t.Fatalf("expected per-request random CSP nonce, got duplicate %q", nonce1)
	}

	req404 := httptest.NewRequest(http.MethodGet, "/not-found", nil)
	rec404 := httptest.NewRecorder()
	b.handleUI(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("GET /not-found status = %d, want 404", rec404.Code)
	}
}

func TestMobileUINoInlineEventHandlers(t *testing.T) {
	html := renderMobileUI("test-nonce")

	inlineHandlerRE := regexp.MustCompile(`(?i)\bon(?:click|change|submit|input|focus|blur|keydown|keyup|keypress|mousedown|mouseup|mouseover|error|load)\s*=`)
	if loc := inlineHandlerRE.FindString(html); loc != "" {
		t.Fatalf("rendered mobile UI still contains inline event handler attribute %q", loc)
	}

	// Verify delegated data-action hooks exist for interactive controls.
	for _, want := range []string{
		`data-action="open-session"`,
		`data-action="pick-q-opt"`,
		`data-action="q-other"`,
		`data-action="submit-question"`,
		`data-action="approve"`,
		`data-action="select-provider"`,
		`addEventListener('click'`,
		`addEventListener('change'`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("mobile UI missing expected delegated handler fragment %q", want)
		}
	}
}

func TestMobileUIEscFunction(t *testing.T) {
	re := regexp.MustCompile(`(?s)function esc\(s\)\s*\{.*?\n\}`)
	fn := re.FindString(mobileUIHTML)
	if fn == "" {
		t.Fatalf("could not locate esc(s) function in mobileUIHTML")
	}

	for _, token := range []string{"&amp;", "&lt;", "&gt;", "&quot;", "&#39;"} {
		if !strings.Contains(fn, token) {
			t.Errorf("esc(s) missing entity replacement %q:\n%s", token, fn)
		}
	}

	if nodePath, err := exec.LookPath("node"); err == nil {
		script := fn + "\n" +
			`const got = esc('<script>alert("x" & \'y\')</script>');` + "\n" +
			`const want = '&lt;script&gt;alert(&quot;x&quot; &amp; &#39;y&#39;)&lt;/script&gt;';` + "\n" +
			`if (got !== want) { console.error('got:', got, 'want:', want); process.exit(1); }` + "\n" +
			`if (esc(null) !== '' || esc(undefined) !== '') { console.error('null/undef failed'); process.exit(1); }`
		if out, err := exec.Command(nodePath, "-e", script).CombinedOutput(); err != nil {
			t.Fatalf("node execution of esc(s) failed: %v\n%s", err, string(out))
		}
	}
}
