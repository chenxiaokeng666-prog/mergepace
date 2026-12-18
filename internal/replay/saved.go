package replay

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"
)

// Keeping a repository's list across restarts (#3452). The kept list lives
// in memory, so every deploy used to make the next Report read ask the code host
// for every pull request of the period and each one's changed files again:
// on a busy repository that was most of the installation's hourly limit.
// Export writes the list as compressed JSON for the database, and Import
// brings it back into an empty Cache, so a new server copy asks the code host only
// for what changed since.

// savedVersion is the format Export writes; Import ignores any other. 1 was
// the list as the host's own pull request type (before replay read through
// the neutral change type, #4301): a copy of it is not read but left to be
// read in full once, as after any restart without a saved list.
const savedVersion = 2

// maxSavedBytes bounds what Import reads back (decompressed).
const maxSavedBytes = 64 << 20

type saved struct {
	V      int         `json:"v"`
	From   time.Time   `json:"from"`
	ReadAt time.Time   `json:"read_at"`
	Pulls  []savedPull `json:"pulls"`
}

type savedPull struct {
	PR       Pull      `json:"pr"`
	FilesFor time.Time `json:"files_for,omitempty"`
	HasFiles bool      `json:"has_files,omitempty"`
}

// Empty reports whether nothing is kept: the next read reads in full.
func (c *Cache) Empty() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readAt.IsZero() || len(c.pulls) == 0
}

// Export is the kept list as compressed JSON for Import; nil when nothing
// is kept.
func (c *Cache) Export() ([]byte, error) {
	c.mu.Lock()
	s := saved{V: savedVersion, From: c.from, ReadAt: c.readAt}
	if !c.readAt.IsZero() {
		s.Pulls = make([]savedPull, 0, len(c.pulls))
		for _, k := range c.pulls {
			s.Pulls = append(s.Pulls, savedPull{PR: k.pr, FilesFor: k.filesFor, HasFiles: k.hasFiles})
		}
	}
	c.mu.Unlock()
	if s.ReadAt.IsZero() || len(s.Pulls) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(s); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Import fills an empty Cache from Export's bytes, dropping what no report
// can show any more (as of now). It changes nothing and returns false when
// the Cache already keeps a list (a read here is newer), or when data is
// empty or of another format. An error means data couldn't be read.
func (c *Cache) Import(data []byte, now time.Time) (bool, error) {
	if len(data) == 0 {
		return false, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, maxSavedBytes+1))
	if err != nil {
		return false, err
	}
	if len(raw) > maxSavedBytes {
		return false, errors.New("replay: saved list too large")
	}
	// Look at the version alone first: another format's pull requests
	// don't fit this one's, and aren't an error, only left to be read again.
	var ver struct {
		V int `json:"v"`
	}
	if err := json.Unmarshal(raw, &ver); err != nil {
		return false, err
	}
	if ver.V != savedVersion {
		return false, nil
	}
	var s saved
	if err := json.Unmarshal(raw, &s); err != nil {
		return false, err
	}
	if s.ReadAt.IsZero() || len(s.Pulls) == 0 || len(s.Pulls) > maxKeptPulls {
		return false, nil
	}
	// Take the read and files locks so no read of this repository is
	// halfway through while the list is replaced.
	c.readMu.Lock()
	defer c.readMu.Unlock()
	c.filesMu.Lock()
	defer c.filesMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.readAt.IsZero() {
		return false, nil
	}
	c.pulls = make(map[int]*kept, len(s.Pulls))
	for _, p := range s.Pulls {
		if p.PR.Number <= 0 {
			continue
		}
		c.pulls[p.PR.Number] = &kept{pr: p.PR, filesFor: p.FilesFor, hasFiles: p.HasFiles}
	}
	c.from, c.readAt = s.From, s.ReadAt
	c.evict(now)
	return true, nil
}

// MergedPull is a merged pull request of the kept list with its changed
// files, for a task's brief (#4600). The body is never kept here.
type MergedPull struct {
	Number   int
	Title    string
	MergedAt time.Time
	Files    []string
}

// Merged is the merged pull requests of the kept list, with their changed
// files, and reads nothing from the code host. It answers false when the
// list is empty or a merged pull request's files haven't been read yet
// (Data.FilesPending would be set): a brief then names none rather than
// name only some. The result is not sorted.
func (c *Cache) Merged() ([]MergedPull, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readAt.IsZero() || len(c.pulls) == 0 {
		return nil, false
	}
	var out []MergedPull
	for _, k := range c.pulls {
		if k.pr.Merged.IsZero() {
			continue
		}
		if !k.hasFiles {
			return nil, false
		}
		out = append(out, MergedPull{Number: k.pr.Number, Title: k.pr.Title, MergedAt: k.pr.Merged, Files: slices.Clone(k.pr.Files)})
	}
	return out, true
}
