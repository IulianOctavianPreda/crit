package session

import (
	"github.com/tomasz-tomczyk/crit/internal/config"
	"github.com/tomasz-tomczyk/crit/internal/diff"
	"github.com/tomasz-tomczyk/crit/internal/vcs"
)

// CommitAnchor records the original line range in an individual Git commit.
type CommitAnchor struct {
	SHA       string `json:"sha"`
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// commitView is a first-parent diff inside the active range focus. It shares
// the enclosing review's files, comment IDs, replies and round state.
type commitView struct {
	focus      Focus
	vc         vcs.VCS
	root       string
	base, head string
	ignore     []string
}

func (s *Session) resolveCommitView(commit string) (commitView, bool) {
	if !vcs.IsCommitish(commit) {
		return commitView{}, false
	}
	s.mu.RLock()
	v := commitView{focus: s.Focus, vc: s.VCS, root: s.RepoRoot, head: commit, ignore: s.IgnorePatterns}
	s.mu.RUnlock()
	if v.focus.Kind != FocusRange || v.vc == nil || v.vc.Name() != "git" {
		return commitView{}, false
	}
	commits, err := v.vc.CommitLog(v.focus.DiffBaseSHA(), v.focus.HeadSHA, v.root)
	if err != nil {
		return commitView{}, false
	}
	for _, c := range commits {
		if c.SHA == commit {
			v.base, err = vcs.ResolveCommitSHA(v.root, commit+"^")
			return v, err == nil
		}
	}
	return commitView{}, false
}

func (v commitView) changes() []vcs.FileChange {
	changes, err := v.vc.ChangedFilesBetweenSHAs(v.base, v.head, v.root)
	if err != nil {
		return nil
	}
	return filterBinary(config.FilterIgnored(changes, v.ignore))
}

// renamesToRangeHead records the one-to-one renames Git detected after the pin.
func (v commitView) renamesToRangeHead() map[string]string {
	renames := make(map[string]string)
	if v.head == v.focus.HeadSHA {
		return renames
	}
	changes, err := v.vc.ChangedFilesBetweenSHAs(v.head, v.focus.HeadSHA, v.root)
	if err == nil {
		for _, change := range changes {
			if change.Status == "renamed" && change.OldPath != "" {
				renames[change.OldPath] = change.Path
			}
		}
	}
	return renames
}

func (v commitView) content(ref, path, oldPath, side string) string {
	if side == "old" && oldPath != "" {
		path = oldPath
	}
	content, _ := v.vc.FileContentAtRef(path, ref, v.root)
	return content
}

// AddCommentAtCommit adds a thread to the enclosing review using the
// selected commit's coordinates. Lines absent from the full diff keep their
// original anchor and appear there as an outdated thread.
func (s *Session) AddCommentAtCommit(path, commit string, c Comment) (Comment, bool) {
	v, ok := s.resolveCommitView(commit)
	if !ok {
		return Comment{}, false
	}
	fc, found := findChange(v.changes(), path)
	if !found {
		return Comment{}, false
	}
	parentPath, parentOldPath := "", ""
	target := path
	renames := v.renamesToRangeHead()
	if renamed := renames[path]; renamed != "" {
		target = renamed
	} else {
		for _, renamed := range renames {
			if renamed == path {
				// This name now belongs to a different file.
				target = ""
				break
			}
		}
	}
	s.mu.RLock()
	if f := s.fileByPathLocked(target); f != nil && !f.Orphaned {
		parentPath, parentOldPath = f.Path, f.OldPath
	}
	s.mu.RUnlock()
	c.CommitAnchor = &CommitAnchor{SHA: v.head, Path: fc.Path, StartLine: c.StartLine, EndLine: c.EndLine}
	if c.Scope != "file" {
		if !v.anchorComment(&c, fc, parentPath, parentOldPath) {
			return Comment{}, false
		}
	} else {
		c.Drifted = parentPath == ""
	}
	if c.Drifted {
		parentPath = path
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Focus != v.focus {
		return Comment{}, false
	}
	f := s.fileByPathLocked(parentPath)
	if f == nil {
		// A file can be changed in this commit and still have no change
		// overall. Its threads must remain reachable in the full review.
		f = &FileEntry{Path: path, Status: fc.Status, FileType: detectFileType(s.languages, path), Orphaned: true}
		s.Files = append(s.Files, f)
	}
	return withAuthoredCommitLines(s.addFileCommentLocked(f, c)), true
}

func (v commitView) anchorComment(c *Comment, fc vcs.FileChange, parentPath, parentOldPath string) bool {
	source, target := v.head, v.focus.HeadSHA
	if c.Side == "old" {
		source, target = v.base, v.focus.DiffBaseSHA()
	}
	from := v.content(source, fc.Path, fc.OldPath, c.Side)
	if c.StartLine < 1 || c.EndLine < c.StartLine || c.EndLine > len(diff.SplitLines(from)) {
		return false
	}
	c.Anchor = extractAnchor(from, c.StartLine, c.EndLine)
	if parentPath == "" {
		c.StartLine, c.EndLine, c.Drifted = 0, 0, true
		return true
	}
	to := v.content(target, parentPath, parentOldPath, c.Side)
	c.StartLine, c.EndLine = projectCommitLines(*c, unchangedCommitLines(from, to))
	if c.StartLine != 0 && !v.containsFullDiffLineRange(*c, parentPath, parentOldPath) {
		c.StartLine, c.EndLine = 0, 0
	}
	c.Drifted = c.StartLine == 0
	return true
}

func (v commitView) containsFullDiffLineRange(c Comment, path, oldPath string) bool {
	hunks, err := v.vc.FileDiffBetweenSHAs(path, oldPath, v.focus.DiffBaseSHA(), v.focus.HeadSHA, v.root, false)
	if err != nil {
		return false
	}
	for _, h := range hunks {
		start, count := h.NewStart, h.NewCount
		if c.Side == "old" {
			start, count = h.OldStart, h.OldCount
		}
		if c.StartLine >= start && c.EndLine < start+count {
			return true
		}
	}
	return false
}

// GetCommitComments returns copies of the current review's comments using the
// selected commit's line numbers. A missing match stays available as a thread
// without an inline position.
func (s *Session) GetCommitComments(commit string) (map[string][]Comment, bool) {
	v, ok := s.resolveCommitView(commit)
	if !ok {
		return nil, false
	}
	changes := v.changes()
	groups := s.commitCommentGroups(v, changes)
	result := make(map[string][]Comment)
	for _, fc := range changes {
		for _, group := range groups[fc.Path] {
			projected := v.projectComments(group.comments, fc, group.path, group.oldPath)
			result[fc.Path] = append(result[fc.Path], projected...)
		}
	}
	return result, true
}

type commitCommentGroup struct {
	path, oldPath string
	comments      []Comment
}

// commitCommentGroups assigns each copied comment to exactly one historical file.
func (s *Session) commitCommentGroups(v commitView, changes []vcs.FileChange) map[string][]commitCommentGroup {
	historicalPaths := make(map[string]string)
	for source, target := range v.renamesToRangeHead() {
		historicalPaths[target] = source
	}
	changed := make(map[string]bool, len(changes))
	for _, fc := range changes {
		changed[fc.Path] = true
	}
	groups := make(map[string][]commitCommentGroup)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.Focus != v.focus {
		return groups
	}
	key := focusKeyFor(v.focus)
	for _, f := range s.Files {
		if len(f.Comments) == 0 {
			continue
		}
		historical := historicalPaths[f.Path]
		if historical == "" {
			historical = f.Path
		}
		byPath := make(map[string][]Comment)
		for _, c := range visibleCommentsLocked(f.Comments, key, v.focus) {
			path := historical
			if a := c.CommitAnchor; a != nil && a.SHA == v.head {
				path = a.Path
			}
			if changed[path] {
				byPath[path] = append(byPath[path], c)
			}
		}
		for path, comments := range byPath {
			groups[path] = append(groups[path], commitCommentGroup{f.Path, f.OldPath, comments})
		}
	}
	return groups
}

func (v commitView) projectComments(comments []Comment, fc vcs.FileChange, parentPath, parentOldPath string) []Comment {
	lineMaps := make(map[string]map[int]int)
	for i, c := range comments {
		switch {
		case c.CommitAnchor != nil && c.CommitAnchor.SHA == v.head && c.CommitAnchor.Path == fc.Path:
			comments[i] = withAuthoredCommitLines(c)
		case c.Scope == "file":
			continue
		default:
			lines, ok := lineMaps[c.Side]
			if !ok {
				lines = v.linesFromRange(fc, parentPath, parentOldPath, c.Side)
				lineMaps[c.Side] = lines
			}
			c.StartLine, c.EndLine = projectCommitLines(c, lines)
			c.Drifted = c.StartLine == 0
			comments[i] = c
		}
	}
	return comments
}

func (v commitView) linesFromRange(fc vcs.FileChange, parentPath, parentOldPath, side string) map[int]int {
	source, target := v.focus.HeadSHA, v.head
	if side == "old" {
		source, target = v.focus.DiffBaseSHA(), v.base
	}
	from := v.content(source, parentPath, parentOldPath, side)
	to := v.content(target, fc.Path, fc.OldPath, side)
	return unchangedCommitLines(from, to)
}

func withAuthoredCommitLines(c Comment) Comment {
	if a := c.CommitAnchor; a != nil {
		c.StartLine, c.EndLine, c.Drifted = a.StartLine, a.EndLine, false
	}
	return c
}

func unchangedCommitLines(from, to string) map[int]int {
	lines := make(map[int]int)
	for _, entry := range diff.ComputeLineDiff(from, to) {
		if entry.Type == "unchanged" {
			lines[entry.OldLine] = entry.NewLine
		}
	}
	return lines
}

func projectCommitLines(c Comment, lines map[int]int) (int, int) {
	start := lines[c.StartLine]
	if c.Drifted || start == 0 || c.EndLine < c.StartLine || c.EndLine-c.StartLine >= len(lines) {
		return 0, 0
	}
	for n := c.StartLine + 1; n <= c.EndLine; n++ {
		if lines[n] != start+(n-c.StartLine) {
			return 0, 0
		}
	}
	return start, start + (c.EndLine - c.StartLine)
}
