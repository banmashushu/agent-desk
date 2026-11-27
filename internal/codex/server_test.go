package codex

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestMain lets the test binary stand in for `codex app-server`.
func TestMain(m *testing.M) {
	if mode := os.Getenv("CODEX_FAKE_SERVER"); mode != "" {
		fakeAppServer(mode)
		return
	}
	os.Exit(m.Run())
}

func fakeAppServer(mode string) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "app-server" {
		fmt.Fprintln(os.Stderr, "fake: expected the app-server argument")
		os.Exit(2)
	}
	if mode == "crash" {
		fmt.Fprintln(os.Stderr, "fake: crashing on purpose")
		os.Exit(1)
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		switch req.Method {
		case "initialize":
			fmt.Printf(`{"id":%d,"result":{"userAgent":"fake"}}`+"\n", *req.ID)
		case "account/rateLimits/read":
			fmt.Printf(`{"id":%d,"result":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":12,"windowDurationMins":10080,"resetsAt":1795963971}}}}`+"\n", *req.ID)
		default:
			fmt.Printf(`{"id":%d,"error":{"code":-32601,"message":"no"}}`+"\n", *req.ID)
		}
	}
}

func fakeServerOptions(mode string) ServerOptions {
	exe, _ := os.Executable()
	return ServerOptions{
		Path:    exe,
		Env:     append(os.Environ(), "CODEX_FAKE_SERVER="+mode),
		Version: "test",
	}
}

func TestStartServerInitializesAndServes(t *testing.T) {
	srv, err := StartServer(testCtx(t), fakeServerOptions("ok"))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	rl, err := srv.Client().RateLimits(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if rl.Snapshot.Primary == nil || rl.Snapshot.Primary.UsedPercent != 12 {
		t.Fatalf("snapshot = %+v", rl.Snapshot)
	}

	srv.Stop()
	select {
	case <-srv.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("server not done after Stop")
	}
	srv.Stop() // stopping twice is harmless
}

func TestStartServerReportsAnEarlyExit(t *testing.T) {
	if _, err := StartServer(testCtx(t), fakeServerOptions("crash")); err == nil {
		t.Fatal("want an error when the server exits at start")
	}
}

func TestStartServerNeedsAPath(t *testing.T) {
	if _, err := StartServer(testCtx(t), ServerOptions{}); err == nil {
		t.Fatal("want an error without a path")
	}
}
