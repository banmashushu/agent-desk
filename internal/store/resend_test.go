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
