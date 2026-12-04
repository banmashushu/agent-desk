package gitx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loggingGit is g run through a script that writes every command line git
// gets to a log, one per line.
func loggingGit(t *testing.T, g Git) (Git, func() []string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$GIT_ARGV_LOG\"\nexec \"$REAL_GIT\" \"$@\"\n"
	wrapper := filepath.Join(dir, "git")
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	logged := Git{Path: wrapper, Env: append(append([]string(nil), g.Env...), "GIT_ARGV_LOG="+log, "REAL_GIT="+g.Path)}
	return logged, func() []string {
		raw, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

var summaryTestLimits = SummaryLimits{PatchBytes: 4 << 10, ListBytes: 1 << 20, NewFiles: 2, NewFileBytes: 64}

func TestSummaryShowsWithoutMergeWork(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	write(t, filepath.Join(repo, "a.txt"), "one\nTWO\n")
	gitIn(t, repo, "add", "a.txt")
	write(t, filepath.Join(repo, "b.txt"), "changed\n")
	write(t, filepath.Join(repo, ".gitignore"), "*.log\n")
	write(t, filepath.Join(repo, "debug.log"), "ignored\n")
	write(t, filepath.Join(repo, "n1.txt"), "first new\n")
	write(t, filepath.Join(repo, "n2.txt"), "second new\n")
	write(t, filepath.Join(repo, "n3.txt"), "third new, not read\n")
	// A new file far larger than anything Summary reads; Changes reads up
	// to 16 MiB of it for its digest.
	f, err := os.Create(filepath.Join(repo, "n4-sparse.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(40 << 20); err != nil {
		t.Fatal(err)
	}
	f.Close()

	logged, argv := loggingGit(t, g)
	sum, err := logged.Summary(ctxT(t), repo, "", summaryTestLimits)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range argv() {
		for _, merge := range []string{"--cached", "symbolic-ref", "--left-right", "--binary"} {
			if strings.Contains(line, merge) {
				t.Fatalf("Summary ran %q, which only the merge view needs", line)
			}
		}
	}
	var names []string
	byName := map[string]FileChange{}
	for _, f := range sum.Files {
		names = append(names, f.Path)
		byName[f.Path] = f
	}
	want := []string{"a.txt", "b.txt", ".gitignore", "n1.txt", "n2.txt", "n3.txt", "n4-sparse.bin"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %v, want %v", names, want)
	}
	for _, read := range []string{".gitignore", "n1.txt"} {
		if byName[read].PatchTruncated || !strings.Contains(sum.Patch, "+++ b/"+read) {
			t.Fatalf("%s was not read", read)
		}
	}
	for _, unread := range []string{"n2.txt", "n3.txt", "n4-sparse.bin"} {
		if !byName[unread].PatchTruncated || strings.Contains(sum.Patch, "b/"+unread) {
			t.Fatalf("%s was read past the limit of %d new files", unread, summaryTestLimits.NewFiles)
		}
	}
	if !sum.Truncated || sum.ListTruncated || len(sum.Patch) > summaryTestLimits.PatchBytes {
		t.Fatalf("truncated %v, list truncated %v, patch %d bytes", sum.Truncated, sum.ListTruncated, len(sum.Patch))
	}
	if strings.Contains(sum.Patch, "debug.log") {
		t.Fatal("an ignored file is in the summary")
	}

	// The merge view is as it was: its digest still covers every new file
	// (one it can read in full: the sparse file is over its limit).
	if err := os.Remove(filepath.Join(repo, "n4-sparse.bin")); err != nil {
		t.Fatal(err)
	}
	ch, err := g.Changes(ctxT(t), repo, "")
	if err != nil || ch.ContentDigest == "" || !ch.Split {
		t.Fatalf("Changes = digest %q split %v, %v", ch.ContentDigest, ch.Split, err)
	}
}

func TestSummaryBoundsEachNewFileAndTheList(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	write(t, filepath.Join(repo, "long.txt"), strings.Repeat("0123456789\n", 100))
	sum, err := g.Summary(ctxT(t), repo, "", summaryTestLimits)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Files) != 1 || !sum.Files[0].PatchTruncated || !sum.Truncated || strings.Count(sum.Patch, "+0123456789") > 64/11+1 {
		t.Fatalf("summary = %+v", sum)
	}
	for i := 0; i < 50; i++ {
		write(t, filepath.Join(repo, "many-"+strings.Repeat("x", 40)+string(rune('a'+i%26))+string(rune('a'+i/26))+".txt"), "")
	}
	small := summaryTestLimits
	small.ListBytes = 500
	sum, err = g.Summary(ctxT(t), repo, "", small)
	if err != nil {
		t.Fatal(err)
	}
	if !sum.ListTruncated || len(sum.Files) >= 51 || len(sum.Files) == 0 {
		t.Fatalf("list truncated %v with %d files", sum.ListTruncated, len(sum.Files))
	}
	for _, f := range sum.Files {
		if !strings.HasSuffix(f.Path, ".txt") {
			t.Fatalf("a name cut short is listed: %q", f.Path)
		}
	}
}

func TestTrimPartialRune(t *testing.T) {
	for in, want := range map[string]string{"": "", "abc": "abc", "a界": "a界", "a\xe7\x95": "a", "a\xe7": "a", "é\xc3": "é"} {
		if got := TrimPartialRune(in); got != want {
			t.Errorf("TrimPartialRune(%q) = %q, want %q", in, got, want)
		}
	}
}
