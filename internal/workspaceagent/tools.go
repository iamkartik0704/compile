package workspaceagent

import (
	"errors"
	"fmt"
	"strings"
)

type workspace struct {
	snapshot snapshot
	edits    map[string]Edit
	read     map[string]bool
	revision int
}

func (w workspace) content(name string) ([]byte, bool) {
	if edit, ok := w.edits[name]; ok {
		return []byte(edit.After), true
	}
	file, ok := w.snapshot.files[name]
	return file.content, ok
}

func (w *workspace) execute(a action) (any, error) {
	if a.Path != "" && !permittedPath(a.Path) {
		return nil, errors.New("use an allowed repository-relative path")
	}
	switch a.Tool {
	case "search":
		return w.search(a.Query, a.Path)
	case "read":
		return w.readFile(a.Path, a.Start, a.Lines)
	case "edit":
		return w.edit(a)
	default:
		return nil, errors.New("unsupported file tool")
	}
}

func inDir(file, dir string) bool {
	return dir == "." || dir == "" || file == dir || strings.HasPrefix(file, dir+"/")
}

type searchHit struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Text string `json:"text,omitempty"`
}

func (w workspace) search(query, scope string) ([]searchHit, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if len(query) > 200 {
		return nil, errors.New("search query exceeds 200 bytes")
	}
	hits := make([]searchHit, 0, 20)
	paths := append([]string(nil), w.snapshot.paths...)
	for _, edit := range sortedEdits(w.edits) {
		if edit.New {
			paths = append(paths, edit.Path)
		}
	}
	// Prioritize filenames so a broad content match cannot hide a requested file.
	for _, file := range paths {
		if inDir(file, scope) && strings.Contains(strings.ToLower(file), query) {
			hits = append(hits, searchHit{Path: file})
			if len(hits) == cap(hits) {
				return hits, nil
			}
		}
	}
	if query == "" {
		return hits, nil
	}
	for _, file := range paths {
		if !inDir(file, scope) {
			continue
		}
		data, _ := w.content(file)
		if !textFile(data) {
			continue
		}
		line := 0
		for text := range strings.SplitSeq(string(data), "\n") {
			line++
			if strings.Contains(strings.ToLower(text), query) {
				hits = append(hits, searchHit{Path: file, Line: line, Text: shorten(text, 160)})
				if len(hits) == cap(hits) {
					return hits, nil
				}
			}
		}
	}
	return hits, nil
}

func (w workspace) readFile(name string, start, count int) (any, error) {
	data, ok := w.content(name)
	if !ok || !textFile(data) {
		return nil, errors.New("file is missing or is outside the supported UTF-8 text size limit")
	}
	if start == 0 {
		start = 1
	}
	if count == 0 {
		count = 80
	}
	lines := strings.Split(string(data), "\n")
	if start < 1 || start > len(lines) || count < 1 || count > 100 {
		return nil, fmt.Errorf("use a start line between 1 and %d and request at most 100 lines", len(lines))
	}
	end := min(start-1+count, len(lines))
	endings := "LF"
	if strings.Contains(string(data), "\r\n") {
		endings = "CRLF or mixed"
	}
	returned := start - 1
	var excerpt strings.Builder
	for _, line := range lines[start-1 : end] {
		if excerpt.Len()+len(line) >= maxObservation {
			if returned == start-1 {
				excerpt.WriteString(shorten(line, maxObservation-8))
				returned++
			}
			break
		}
		if returned >= start {
			excerpt.WriteByte('\n')
		}
		excerpt.WriteString(line)
		returned++
	}
	w.read[name] = true
	return struct {
		Start int    `json:"start"`
		End   int    `json:"end"`
		Total int    `json:"total"`
		EOL   string `json:"lineEndings"`
		Text  string `json:"text"`
	}{start, returned, len(lines), endings, excerpt.String()}, nil
}

func (w *workspace) edit(a action) (any, error) {
	before, exists := w.content(a.Path)
	proposal, staged := w.edits[a.Path]
	if !staged && len(w.edits) == maxEdits {
		return nil, errors.New("the proposal already contains 12 edited files")
	}
	if !permittedPath(a.Path) || !textFile([]byte(a.Replacement)) {
		return nil, errors.New("use an allowed path and UTF-8 replacement text")
	}
	after := a.Replacement
	if a.Create {
		if exists || a.Search != "" || w.conflicts(a.Path) {
			return nil, errors.New("the new path conflicts with a snapshot file or proposal")
		}
	} else {
		if !exists || !w.read[a.Path] || !textFile(before) {
			return nil, errors.New("read the text file before staging an edit")
		}
		current := string(before)
		index := strings.Index(current, a.Search)
		if a.Search == "" || index < 0 || strings.Contains(current[index+1:], a.Search) {
			return nil, errors.New("search must match exactly one occurrence in the current proposal")
		}
		after = current[:index] + a.Replacement + current[index+len(a.Search):]
		if after == current {
			return nil, errors.New("the edit makes no change")
		}
	}
	if !textFile([]byte(after)) {
		return nil, errors.New("the edited file exceeds the 256 KiB text limit")
	}
	if !staged {
		proposal = Edit{Path: a.Path, Before: string(before), New: a.Create}
	}
	proposal.After = after
	if !proposal.New && proposal.Before == after {
		delete(w.edits, a.Path)
	} else {
		w.edits[a.Path] = proposal
	}
	w.revision++
	return fmt.Sprintf("Staged revision %d with %d edited file(s).", w.revision, len(w.edits)), nil
}

func (w workspace) conflicts(name string) bool {
	name = strings.ToLower(name)
	sameOrAncestor := func(other string) bool {
		other = strings.ToLower(other)
		return inDir(other, name) || inDir(name, other)
	}
	for _, file := range w.snapshot.paths {
		if sameOrAncestor(file) {
			return true
		}
	}
	for file := range w.edits {
		if sameOrAncestor(file) {
			return true
		}
	}
	return false
}
