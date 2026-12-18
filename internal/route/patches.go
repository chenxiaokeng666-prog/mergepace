package route

import (
	"context"
	"errors"

	"github.com/mergepace/mergepace/internal/github"
)

// A head's added lines, read through the git host adapter, for rules that
// look at what a change writes (adds_pattern; projects design, "Rule
// checks (no AI)"). The types are the core's own: no git host type is in
// them. Callers keep results (does a line match) and never the text: the
// patch text is never stored, logged or put in an error.

// MaxPatchFiles is the most files a PatchSource reads for one pull
// request; with more, Patches.Complete is false.
const MaxPatchFiles = 300

// AddedLine is a line a pull request adds, with its number in the new file.
type AddedLine struct {
	Line int
	Text string
}

// FilePatch is what one changed file adds.
type FilePatch struct {
	Path string
	// Previous is a renamed file's old name ("" when it wasn't renamed).
	Previous string
	// Additions and Deletions are the file's lines added and deleted, as
	// the host counts them (also when its patch was cut or left out).
	Additions, Deletions int
	Added                []AddedLine
	// Cut: the host left the patch out or cut it short, so Added may miss
	// lines. A rule that needs every added line treats it as a match
	// failure (fail closed).
	Cut bool
}

// Patches is a pull request's added lines.
type Patches struct {
	Files []FilePatch
	// Complete is false when the pull request has more than MaxPatchFiles
	// files: files past them are missing, so a rule fails closed.
	Complete bool
}

// PatchSource is the optional part of a Source that reads a pull request's
// added lines. Read it when the head, or the principles in force, change
// (once per head per burst), never on a timer. A Source without it makes
// adds_pattern fail closed.
type PatchSource interface {
	PullPatches(ctx context.Context, owner, name string, number int) (Patches, error)
}

// PatchesOf returns src's PatchSource, or false when it has none.
func PatchesOf(src Source) (PatchSource, bool) {
	ps, ok := src.(PatchSource)
	return ps, ok
}

// ErrNoPatchSource is what ReadPatches answers for a Source that can't read
// added lines.
var ErrNoPatchSource = errors.New("this git host can't list a pull request's added lines")

// ReadPatches reads pull request number's added lines through src. An
// error is the host's (never carrying patch text) or ErrNoPatchSource.
func ReadPatches(ctx context.Context, src Source, owner, name string, number int) (Patches, error) {
	ps, ok := PatchesOf(src)
	if !ok {
		return Patches{}, ErrNoPatchSource
	}
	return ps.PullPatches(ctx, owner, name, number)
}

// githubPatches is the GitHub client as a PatchSource: its answer is in
// github's types, converted here, so the core's types stay vendor-free
// (github can't import route).
type githubPatches interface {
	PullPatches(ctx context.Context, owner, name string, number int) (github.PullPatches, error)
}

// PatchSourceFrom wraps the GitHub client's reader as a PatchSource.
// Source is still github-typed today; the git host adapter (#349) will
// give each host the route types directly and this goes.
func PatchSourceFrom(c githubPatches) PatchSource { return ghPatchSource{c} }

type ghPatchSource struct{ c githubPatches }

func (g ghPatchSource) PullPatches(ctx context.Context, owner, name string, number int) (Patches, error) {
	p, err := g.c.PullPatches(ctx, owner, name, number)
	if err != nil {
		return Patches{}, err
	}
	out := Patches{Complete: p.Complete, Files: make([]FilePatch, len(p.Files))}
	for i, f := range p.Files {
		fp := FilePatch{Path: f.Path, Previous: f.Previous, Additions: f.Additions, Deletions: f.Deletions, Cut: f.Cut, Added: make([]AddedLine, len(f.Added))}
		for j, a := range f.Added {
			fp.Added[j] = AddedLine{Line: a.Line, Text: a.Text}
		}
		out.Files[i] = fp
	}
	return out, nil
}
