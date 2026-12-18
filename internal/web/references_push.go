package web

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules/sources"
	"github.com/mergepace/mergepace/internal/store"
)

// A push moves git references (docs/design/projects, "Who moves a pin"):
// the code host's push event for the branch a git reference reads asks
// for its read at once (git references aren't read on a timer), and the
// pin moves on its own only when the code host reports that branch
// protected with required reviews and the read finds the commit pushed.
// Otherwise the new version is held for a person to accept. The push is
// saved with the references (store.DB.NoteReferencePush), so whichever
// server copy reads them, after a restart too, decides the same.

// ReferencePushStore is the part of the database a push reads and writes
// through; the launcher store has it, found by type assertion as
// ReferenceStore is. Without it a push asks for no read.
type ReferencePushStore interface {
	// ReferencesTo are the references that read the repository with
	// repoID on host, by its saved ID, whatever their addresses call it.
	ReferencesTo(ctx context.Context, host, repoID string) ([]store.StoredReference, error)
	// NoteReferencePush asks for the read of ids at now, with push.
	NoteReferencePush(ctx context.Context, ids []int64, push store.ReferencePush, now time.Time) error
}

// referencePushStore is the store pushes use, or nil.
func (s *Server) referencePushStore() ReferencePushStore {
	if s.Launch.Store != nil {
		if ps, ok := s.Launch.Store.(ReferencePushStore); ok {
			return ps
		}
	}
	return nil
}

// referencesAfterPush asks for the read of the git references that read
// the branch p pushed (by the repository's ID, so a renamed repository's
// references still follow it, and one that took its old name never
// does). Branch protection is read once per push, only when a reference
// reads that branch; a read that fails counts as not protected (held).
// It fails only when the database couldn't be read or written: the
// delivery is then tried again, since nothing else reads the reference.
func (s *Server) referencesAfterPush(ctx context.Context, p *webhookPayload) error {
	db := s.referencePushStore()
	if db == nil || s.GitHub == nil || p.Deleted || p.Repository == nil || p.Repository.ID <= 0 {
		return nil
	}
	branch, ok := strings.CutPrefix(p.Ref, "refs/heads/")
	if !ok || branch == "" {
		return nil // a tag
	}
	refs, err := db.ReferencesTo(ctx, strings.ToLower(s.GitHub.Host()), strconv.FormatInt(p.Repository.ID, 10))
	if err != nil || len(refs) == 0 {
		return err
	}
	var ids []int64
	exact := true // every reference names its branch, or reads the default one the delivery names
	for _, r := range refs {
		_, want, wiki, err := sources.GitPlace(r.Address)
		if err != nil || wiki {
			continue // a wiki's pages aren't pushed to its repository's branches
		}
		if want == "" {
			want = p.Repository.DefaultBranch
		}
		switch {
		case want == branch:
		case want == "":
			// The delivery doesn't say which branch is the default: read
			// it, and hold what it finds.
			exact = false
		default:
			continue
		}
		ids = append(ids, r.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	var push store.ReferencePush
	owner, name, _ := strings.Cut(p.Repository.FullName, "/")
	if exact && owner != "" && name != "" && p.After != "" {
		required, err := s.GitHub.ReviewsRequired(ctx, owner, name, branch)
		if err != nil {
			s.Log.Warn("references: couldn't read the branch's protection, so a new version is held for a person to accept", "repo", p.Repository.FullName, "branch", branch, "err", err)
		}
		if required {
			push = store.ReferencePush{Head: p.After, By: pushedBy(branch, p)}
		}
	}
	if err := db.NoteReferencePush(ctx, ids, push, s.Now()); err != nil {
		return err
	}
	s.Log.Info("references: a push asked for a read", "repo", p.Repository.FullName, "branch", branch, "references", len(ids), "moves", push.Head != "")
	return nil
}

// pushedBy is who moved a pin by pushing, as the audit says it: "push to
// protected main by octo", or without the login when the delivery names
// no account Mergepace can show.
func pushedBy(branch string, p *webhookPayload) string {
	by := "push to protected " + branch
	if p.Sender != nil && plainLogin(p.Sender.Login) {
		by += " by " + p.Sender.Login
	}
	return by
}
