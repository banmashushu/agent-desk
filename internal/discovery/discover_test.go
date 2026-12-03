package discovery

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"agent-desk/internal/agent"
)

func TestInferProtocolFromHelp(t *testing.T) {
	tests := []struct {
		name      string
		help      string
		wantProto agent.Protocol
		wantArg   string
	}{
		{"gemini experimental acp", "Usage: gemini\n  --experimental-acp  Start ACP server\n", agent.ProtocolACP, "--experimental-acp"},
		{"flag acp", "Usage: zcode\n  --acp   Run Agent Client Protocol over stdio\n", agent.ProtocolACP, "--acp"},
		{"subcommand acp", "Commands:\n  acp     Start ACP stdio server\n  chat    Interactive chat\n", agent.ProtocolACP, "acp"},
		{"claude stream json", "Options:\n  --output-format stream-json\n  --input-format stream-json\n", agent.ProtocolClaude, ""},
		{"zcode headless prompt", "Usage: zcode\n  --prompt <text>  Run a headless coding task\n  --mode <mode>\n", agent.ProtocolCLI, "--prompt"},
		{"short prompt flag", "Usage: tool\n  -p, --print  Run non-interactively\n", agent.ProtocolCLI, "-p"},
		{"plain positional", "Usage: mytool <task>\n", agent.ProtocolCLI, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			proto, args := InferProtocolFromHelp(tc.help)
			if proto != tc.wantProto {
				t.Fatalf("proto = %q, want %q", proto, tc.wantProto)
			}
			gotArg := ""
			if len(args) > 0 {
				gotArg = args[0]
			}
			if gotArg != tc.wantArg {
				t.Fatalf("first arg = %q, want %q (all=%v)", gotArg, tc.wantArg, args)
			}
		})
	}
}

func TestScanDiscoversZCodeCatalogAndWildcardACP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable script fixture uses POSIX mode bits")
	}
	dir := t.TempDir()
	writeBin := func(name, help string) {
		p := filepath.Join(dir, name)
		content := "#!/bin/sh\ncat <<'EOF'\n" + help + "\nEOF\n"
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate newly installed zcode (--prompt CLI), opencode (ACP), custom-bot-acp (wildcard),
	// and a redundant codex-acp wrapper that should be skipped.
	writeBin("zcode", "Usage: zcode\n  --prompt <text>  Run headless task\n  --mode yolo\n")
	writeBin("opencode", "Usage: opencode acp\n")
	writeBin("mybot-acp", "ACP server")
	writeBin("codex-acp", "Redundant wrapper")

	found := Scan(context.Background(), Options{
		ExtraDirs:     []string{dir},
		OnlyExtraDirs: true,
	})
	byID := map[agent.Provider]agent.ProviderInfo{}
	for _, info := range found {
		byID[info.ID] = info
	}

	zc, ok := byID["zcode"]
	if !ok {
		t.Fatalf("expected zcode to be discovered; got %+v", found)
	}
	if zc.Name != "ZCode" || zc.Protocol != agent.ProtocolCLI || len(zc.Args) != 1 || zc.Args[0] != "--prompt" {
		t.Fatalf("unexpected zcode info: %+v", zc)
	}

	oc, ok := byID["opencode"]
	if !ok || oc.Protocol != agent.ProtocolACP || len(oc.Args) != 1 || oc.Args[0] != "acp" {
		t.Fatalf("unexpected opencode info: %+v", oc)
	}

	mb, ok := byID["mybot"]
	if !ok || mb.Protocol != agent.ProtocolACP || len(mb.Args) != 0 {
		t.Fatalf("expected wildcard mybot-acp as ACP with empty args, got %+v", mb)
	}

	if _, dup := byID[agent.Codex]; dup {
		t.Fatalf("codex-acp should have been filtered as redundant wrapper")
	}
}

func TestScanPrefersZCodeACPServerWhenPresent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable script fixture uses POSIX mode bits")
	}
	dir := t.TempDir()
	for _, name := range []string{"zcode", "zcode-acp-server"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	found := Scan(context.Background(), Options{
		ExtraDirs:     []string{dir},
		OnlyExtraDirs: true,
	})
	if len(found) != 1 || found[0].ID != "zcode" || found[0].Protocol != agent.ProtocolACP || len(found[0].Args) != 0 {
		t.Fatalf("expected zcode-acp-server to take priority as native ACP, got %+v", found)
	}
}
