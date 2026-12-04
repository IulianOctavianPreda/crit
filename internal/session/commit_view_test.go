package session

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tomasz-tomczyk/crit/internal/vcs"
)

func TestCommitViewProjectsRename(t *testing.T) {
	dir := initTestRepo(t)
	const oldPath, path = "old.txt", "new.txt"
	var lines []string
	for i := 1; i <= 20; i++ {
		lines = append(lines, fmt.Sprintf("original line %d", i))
	}
	base := commitAt(t, dir, oldPath, strings.Join(lines, "\n")+"\n", "original file")
	lines[1] = "changed line 2"
	edited := commitAt(t, dir, oldPath, strings.Join(lines, "\n")+"\n", "edit file")
	gitT(t, dir, "mv", oldPath, path)
	gitT(t, dir, "commit", "-m", "rename file")
	head := gitT(t, dir, "rev-parse", "HEAD")

	s := &Session{
		Mode: "git", RepoRoot: dir, OutputDir: t.TempDir(), ReviewRound: 1, VCS: &vcs.GitVCS{},
	}
	t.Cleanup(s.QuiesceForTest)
	if err := s.SetFocus(Focus{Kind: FocusRange, BaseSHA: base, HeadSHA: head, DiffScope: DiffScopeLayer}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ side, wantAnchor string }{{"", "changed line 2"}, {"old", "original line 2"}} {
		posted, ok := s.AddCommentAtCommit(oldPath, edited, Comment{
			StartLine: 2, EndLine: 2, Scope: "line", Side: tc.side, Body: "review comment",
		})
		if !ok || posted.Anchor != tc.wantAnchor {
			t.Fatalf("post on side %q = %+v, %v", tc.side, posted, ok)
		}
	}
	full := s.GetComments(path)
	if len(full) != 2 || len(s.GetComments(oldPath)) != 0 {
		t.Fatalf("full review has %v on new path and %v on old path", full, s.GetComments(oldPath))
	}
	existing, ok := s.AddComment(path, 2, 2, "", "full review comment", "", "", "")
	if !ok {
		t.Fatal("adding full review comment failed")
	}
	pinned, ok := s.GetCommitComments(edited)
	if !ok || len(pinned[oldPath]) != 3 || pinned[oldPath][2].ID != existing.ID {
		t.Fatalf("selected commit has %+v, want all three threads at old path", pinned)
	}
	for _, c := range pinned[oldPath] {
		if c.StartLine != 2 || c.EndLine != 2 || c.Drifted {
			t.Errorf("selected commit comment = %+v, want an anchor at line 2", c)
		}
	}
}

func TestCommitViewDoesNotReuseAnUnrelatedPath(t *testing.T) {
	dir := initTestRepo(t)
	const previous, current = "old.txt", "new.txt"
	original := strings.Repeat("original file\n", 20)
	commitAt(t, dir, previous, original, "original file")
	base := commitAt(t, dir, current, "unrelated file\n", "unrelated file")
	gitT(t, dir, "rm", current)
	selected := commitAt(t, dir, previous, "review this line\n"+original, "remove unrelated file and edit original")
	gitT(t, dir, "mv", previous, current)
	gitT(t, dir, "commit", "-m", "replace the unrelated path")
	head := gitT(t, dir, "rev-parse", "HEAD")

	s := &Session{
		Mode: "git", RepoRoot: dir, OutputDir: t.TempDir(), ReviewRound: 1, VCS: &vcs.GitVCS{},
	}
	t.Cleanup(s.QuiesceForTest)
	if err := s.SetFocus(Focus{Kind: FocusRange, BaseSHA: base, HeadSHA: head, DiffScope: DiffScopeLayer}); err != nil {
		t.Fatal(err)
	}
	renamed, ok := s.AddCommentAtCommit(previous, selected, Comment{StartLine: 1, EndLine: 1, Scope: "line", Body: "rename"})
	if !ok {
		t.Fatal("comment on edited file rejected")
	}
	deleted, ok := s.AddCommentAtCommit(current, selected, Comment{StartLine: 1, EndLine: 1, Side: "old", Scope: "line", Body: "delete"})
	if !ok {
		t.Fatal("comment on deleted file rejected")
	}
	pinned, ok := s.GetCommitComments(selected)
	if !ok || len(pinned[previous]) != 1 || len(pinned[current]) != 1 ||
		pinned[previous][0].ID != renamed.ID || pinned[current][0].ID != deleted.ID {
		t.Fatalf("selected commit comments = %+v, want one distinct thread per path", pinned)
	}
	for _, f := range s.GetSessionInfoScoped("all", selected).Files {
		if f.CommentCount != 1 {
			t.Errorf("%s has %d comments in the file list, want 1", f.Path, f.CommentCount)
		}
	}
	full := s.GetComments(current)
	if len(full) != 2 || full[0].StartLine != 1 || full[0].Drifted || full[1].StartLine != 0 || !full[1].Drifted {
		t.Errorf("full review comments = %+v, want the rename anchored and deletion outdated", full)
	}
}
