package store

import (
	"testing"
)

func TestResendsAreKeptUntilForgotten(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	const id = "s1"
	if list, err := s.Resends(id); err != nil || len(list) != 0 {
		t.Fatalf("none yet = %+v, %v", list, err)
	}
	files := []string{"/tmp/a.txt"}
	for _, r := range []Resend{{ID: "r1", Text: "one", Files: files}, {ID: "r2", Text: "two"}, {ID: "r1", Text: "dup"}} {
		if err := s.AddResend(id, r); err != nil {
			t.Fatal(err)
		}
	}
	files[0] = "/tmp/changed"
	// Another store on the same directory, as after a restart.
	again, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	list, err := again.Resends(id)
	if err != nil || len(list) != 2 || list[0].Text != "one" || list[0].Files[0] != "/tmp/a.txt" || list[1].ID != "r2" {
		t.Fatalf("kept = %+v, %v", list, err)
	}
	if err := again.RemoveResend(id, "r1"); err != nil {
		t.Fatal(err)
	}
	if err := again.RemoveResend(id, "nope"); err != nil {
		t.Fatal(err)
	}
	if list, _ := again.Resends(id); len(list) != 1 || list[0].ID != "r2" {
		t.Fatalf("after remove = %+v", list)
	}
	if err := again.Delete([]string{id}); err != nil {
		t.Fatal(err)
	}
	if list, _ := again.Resends(id); len(list) != 0 {
		t.Fatalf("after delete = %+v", list)
	}
	if err := again.AddResend("../bad", Resend{ID: "x"}); err == nil {
		t.Fatal("a bad session ID was accepted")
	}
}

func TestAResendTakenButNotLoggedIsMarkedSent(t *testing.T) {
	s, err := OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddResend("s1", Resend{ID: "r1", Text: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkResendSent("s1", "r1"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkResendSent("s1", "missing"); err != nil {
		t.Fatal(err)
	}
	// Adding the same ID again leaves the mark as it is.
	if err := s.AddResend("s1", Resend{ID: "r1", Text: "one"}); err != nil {
		t.Fatal(err)
	}
	list, err := s.Resends("s1")
	if err != nil || len(list) != 1 || !list[0].Sent || list[0].Text != "one" {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestKeepResendSaysWhetherItMadeTheRecord(t *testing.T) {
	s, err := OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.KeepResend("s1", Resend{ID: "r1", Text: "one", ItemID: "u-1"})
	if err != nil || !created {
		t.Fatalf("first = %v, %v", created, err)
	}
	created, err = s.KeepResend("s1", Resend{ID: "r1", Text: "other"})
	if err != nil || created {
		t.Fatalf("again = %v, %v", created, err)
	}
	if list, _ := s.Resends("s1"); len(list) != 1 || list[0].Text != "one" || list[0].ItemID != "u-1" {
		t.Fatalf("list = %+v", list)
	}
}
