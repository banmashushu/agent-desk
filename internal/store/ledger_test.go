package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func newLedger(t *testing.T) (*Ledger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state", "reset-credits.json")
	l, err := OpenLedger(path, func() time.Time { return t0 })
	if err != nil {
		t.Fatal(err)
	}
	return l, path
}

func TestBeginPersistsBeforeReturning(t *testing.T) {
	l, path := newLedger(t)
	keys := 0
	r, err := l.Begin("credit-1", func() string { keys++; return "key-1" })
	if err != nil {
		t.Fatal(err)
	}
	if r.CreditID != "credit-1" || r.Key != "key-1" || r.State != StatePending || !r.StartedAt.Equal(t0) {
		t.Fatalf("redemption = %+v", r)
	}

	reopened, err := OpenLedger(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	pending := reopened.Pending()
	if len(pending) != 1 || pending[0].Key != "key-1" {
		t.Fatalf("pending after reopen = %+v", pending)
	}
}

func TestBeginReusesThePendingKey(t *testing.T) {
	l, _ := newLedger(t)
	if _, err := l.Begin("credit-1", func() string { return "key-1" }); err != nil {
		t.Fatal(err)
	}
	r, err := l.Begin("credit-1", func() string { t.Fatal("made a new key for a pending credit"); return "" })
	if err != nil {
		t.Fatal(err)
	}
	if r.Key != "key-1" {
		t.Fatalf("key = %q, want the pending one", r.Key)
	}
}

func TestFinishClearsPendingAndPersists(t *testing.T) {
	l, path := newLedger(t)
	if _, err := l.Begin("credit-1", func() string { return "key-1" }); err != nil {
		t.Fatal(err)
	}
	if err := l.Finish("credit-1", "reset"); err != nil {
		t.Fatal(err)
	}
	if len(l.Pending()) != 0 {
		t.Fatal("still pending after finish")
	}
	reopened, err := OpenLedger(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.Pending()) != 0 {
		t.Fatal("pending again after reopen")
	}
	if r, ok := reopened.Get("credit-1"); !ok || r.State != StateDone || r.Outcome != "reset" {
		t.Fatalf("record = %+v, %v", r, ok)
	}
}

func TestFinishUnknownCredit(t *testing.T) {
	l, _ := newLedger(t)
	if err := l.Finish("missing", "reset"); err == nil {
		t.Fatal("want an error for a credit that was never begun")
	}
}

func TestBeginAfterDoneStartsANewKey(t *testing.T) {
	l, _ := newLedger(t)
	l.Begin("credit-1", func() string { return "key-1" })
	l.Finish("credit-1", "nothingToReset")
	r, err := l.Begin("credit-1", func() string { return "key-2" })
	if err != nil || r.Key != "key-2" {
		t.Fatalf("r = %+v, err = %v", r, err)
	}
}

func TestLedgerFilesArePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits do not apply on Windows")
	}
	l, path := newLedger(t)
	if _, err := l.Begin("credit-1", func() string { return "key-1" }); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("file mode = %o, want 600", perm)
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if perm := dir.Mode().Perm(); perm != 0o700 {
		t.Fatalf("dir mode = %o, want 700", perm)
	}
}

func TestOpenLedgerRejectsCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reset-credits.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLedger(path, time.Now); err == nil {
		t.Fatal("want an error for a corrupt ledger")
	}
}

func TestOpenLedgerRejectsNewerVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reset-credits.json")
	if err := os.WriteFile(path, []byte(`{"version":99,"redemptions":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLedger(path, time.Now); err == nil {
		t.Fatal("want an error for a ledger from a newer version")
	}
}
