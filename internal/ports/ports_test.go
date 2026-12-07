package ports

import (
	"os"
	"testing"
)

func TestParseLsofOutput(t *testing.T) {
	sample := `COMMAND   PID USER   FD   TYPE DEVICE SIZE/OFF NODE NAME
node    12345 user   22u  IPv6  0x123      0t0  TCP 127.0.0.1:5173 (LISTEN)
node    12345 user   23u  IPv4  0x124      0t0  TCP *:5173 (LISTEN)
go      22222 user   10u  IPv6  0x456      0t0  TCP *:3000 (LISTEN)
`
	got := ParseLsofOutput(sample)
	if len(got) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(got), got)
	}
	if got[0].Port != 3000 || got[0].Command != "go" || got[0].URL() != "http://localhost:3000" {
		t.Fatalf("first entry = %+v", got[0])
	}
	if got[1].Port != 5173 || got[1].PID != 12345 {
		t.Fatalf("second entry = %+v", got[1])
	}
}

func TestParseNetstatOutput(t *testing.T) {
	sample := `
  Proto  Local Address          Foreign Address        State           PID
  TCP    0.0.0.0:8080           0.0.0.0:0              LISTENING       4321
  TCP    [::]:5173              [::]:0                 侦听            5432
  TCP    127.0.0.1:3000         0.0.0.0:0              ESTABLISHED     9999
`
	got := ParseNetstatOutput(sample)
	if len(got) != 2 || got[0].Port != 5173 || got[0].PID != 5432 || got[1].Port != 8080 || got[1].PID != 4321 {
		t.Fatalf("got = %+v", got)
	}
}

func TestKillRefusesProtectedPIDs(t *testing.T) {
	if err := Kill(os.Getpid()); err == nil {
		t.Fatal("expected Kill(self) to be refused")
	}
	if err := KillProtected(987654, 987654); err == nil {
		t.Fatal("expected KillProtected to refuse protected PID")
	}
}
