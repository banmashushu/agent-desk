package gitx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// tracedGit is g with git's own trace of every command it runs written to a
// file, as git does on any system; commands returns the git commands run.
func tracedGit(t *testing.T, g Git) (Git, func() []string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "trace.log")
	traced := Git{Path: g.Path, Env: append(append([]string(nil), g.Env...), "GIT_TRACE="+log)}
	return traced, func() []string {
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatalf("no git trace: %v", err)
		}
		var cmds []string
		for _, line := range strings.Split(string(raw), "\n") {
			if _, cmd, ok := strings.Cut(line, "trace: built-in: "); ok {
				cmds = append(cmds, cmd)
			}
		}
		return cmds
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

	traced, commands := tracedGit(t, g)
	sum, err := traced.Summary(ctxT(t), repo, "", summaryTestLimits)
	if err != nil {
		t.Fatal(err)
	}
	ran := commands()
	if !strings.Contains(strings.Join(ran, "\n"), "ls-files --others") {
		t.Fatalf("the trace does not show Summary's commands: %q", ran)
	}
	for _, line := range ran {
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

func TestSummaryCutsANewFileAtAWholeCharacter(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	body := strings.Repeat("界", 6000) // three bytes each
	write(t, filepath.Join(repo, "zh.txt"), body)
	lim := SummaryLimits{PatchBytes: 64 << 10, ListBytes: 1 << 20, NewFiles: 4, NewFileBytes: 16 << 10}
	sum, err := g.Summary(ctxT(t), repo, "", lim)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(sum.Patch) {
		t.Fatal("the summary's patch is not valid UTF-8")
	}
	if strings.Contains(sum.Patch, "No newline at end of file") {
		t.Fatal("a file read in part is said to end without a newline")
	}
	if len(sum.Files) != 1 || !sum.Files[0].PatchTruncated || !strings.Contains(sum.Patch, "+"+strings.Repeat("界", (16<<10)/3)) {
		t.Fatalf("summary = %+v", sum.Files)
	}

	// The merge patch, and the Changes view of a file it reads whole, are
	// as before.
	patch, err := g.Patch(ctxT(t), repo, "HEAD")
	if err != nil || !strings.Contains(string(patch), "+"+body) {
		t.Fatalf("merge patch lost the file: %v", err)
	}
	write(t, filepath.Join(repo, "zh.txt"), "中文 and English")
	ch, err := g.Changes(ctxT(t), repo, "")
	if err != nil || !strings.Contains(ch.Patch, "+中文 and English\n\\ No newline at end of file\n") || ch.Files[0].PatchTruncated {
		t.Fatalf("Changes = %q, %v", ch.Patch, err)
	}
	sum, err = g.Summary(ctxT(t), repo, "", lim)
	if err != nil || sum.Patch != ch.Patch || sum.Truncated {
		t.Fatalf("a whole small file reads differently in Summary: %q vs %q, %v", sum.Patch, ch.Patch, err)
	}
}
