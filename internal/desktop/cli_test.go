package desktop

import (
	"bytes"
	"strings"
	"testing"
)

func TestCLISubcommandsAndNonCLIArgs(t *testing.T) {
	// Normal GUI flags / deep links must NOT be intercepted as CLI commands.
	if _, handled := RunCLI(nil); handled {
		t.Fatal("empty args should not be handled by CLI")
	}
	if _, handled := RunCLI([]string{"-psn_0_12345"}); handled {
		t.Fatal("macOS -psn arg should not be handled by CLI")
	}
	if _, handled := RunCLI([]string{"agentdesk://new?prompt=hi"}); handled {
		t.Fatal("deep link URL should not be handled by CLI")
	}

	var out, errBuf bytes.Buffer
	if code := runCLIWithIO([]string{"version"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "agent-desk") {
		t.Fatalf("version = (%d, %q)", code, out.String())
	}

	out.Reset()
	if code := runCLIWithIO([]string{"workflows"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "builtin:ci-autofix") {
		t.Fatalf("workflows = (%d, %q)", code, out.String())
	}

	out.Reset()
	if code := runCLIWithIO([]string{"help"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "agent-desk rerun") || !strings.Contains(out.String(), "agent-desk runs") {
		t.Fatalf("help missing rerun/runs usage: (%d, %q)", code, out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLIWithIO([]string{"rerun"}, &out, &errBuf); code != 2 || !strings.Contains(errBuf.String(), "--run-id is required") {
		t.Fatalf("rerun without --run-id = (%d, %q)", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	t.Setenv("HOME", t.TempDir())
	if code := runCLIWithIO([]string{"runs", "--json"}, &out, &errBuf); code != 0 || strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("runs --json = (%d, out=%q, err=%q), want []", code, out.String(), errBuf.String())
	}

	// Verify workflow deep link parser.
	wfLink, ok := parseWorkflowLink("agentdesk://workflow/ci-autofix?path=%2Frepo&task=fix+tests")
	if !ok || wfLink.ID != "ci-autofix" || wfLink.Path != "/repo" || wfLink.Task != "fix tests" {
		t.Fatalf("parseWorkflowLink = (%+v, %v)", wfLink, ok)
	}
	if _, ok := parseWorkflowLink("agentdesk://workflow/"); ok {
		t.Fatal("empty workflow ID should be ignored")
	}
}
