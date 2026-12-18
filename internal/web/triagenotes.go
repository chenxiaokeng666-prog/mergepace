package web

// Triage notes (#5597, part 3 of #867; docs/design/launch/README.md,
// "A ready-made team", Triage): a triage run sends one note about the
// outside issue its start names with the triage_note tool: a short neutral
// summary, a guess at its kind and the files it may touch. Only a triage
// start may, and only for its own issue: through the connector, the run
// that took the start with start_info, while it is open; with a key, a
// triage agent's start key, while its start is open. The note is outside
// text: it is kept as data, never handed on as instructions, and its text
// goes nowhere else: not in a log, an error, an event or the answer, which
// says only "Saved".

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/store"
)

// TriageNoteStore keeps triage notes (store.DB's).
type TriageNoteStore interface {
	SaveTriageNote(ctx context.Context, n store.TriageNote) error
}

var _ TriageNoteStore = (*store.DB)(nil)

// triageNoteBodyMax bounds a note's arguments: the summary's 2,000
// characters at up to 4 bytes each, and 50 files of 300 bytes, with room
// for the rest.
const triageNoteBodyMax = 32 << 10

// The words of triage_note's answers.
const (
	// msgTriageWho says who may send a note, and what to do next.
	msgTriageWho = "Only a triage run Mergepace started sends triage notes, with its own start ID (s-…, from the end of the message that started it). Without one, stop here."
	// msgTriageOff is the answer when nothing can keep a note.
	msgTriageOff = "Triage notes need Mergepace's database, and this server has none. Stop here: nothing was saved."
	// msgTriageSaveFailed is the answer when keeping one failed.
	msgTriageSaveFailed = "Mergepace couldn't save the note just now: nothing was saved. Try again in a minute."
	// msgTriageExists is the answer to a second note of the same issue.
	msgTriageExists = "This issue has a triage note already, and only one is kept. Stop here: your note wasn't saved."
	// msgTriageNoIssue is the answer when the start names no issue.
	msgTriageNoIssue = "This start names no issue to triage, so there is nothing to send a note about. Stop here: nothing was saved."
	// msgTriageFields is the answer to arguments that aren't a note.
	msgTriageFields = "Send the note as a JSON object: summary, kind (bug, feature, question or duplicate), files, duplicate_of for a duplicate, and your start_id; optionally repo and issue."
	// msgTriageTooBig is the answer to arguments past triageNoteBodyMax.
	msgTriageTooBig = `A note is at most 32 KB: keep "summary" to 2,000 characters and "files" to 50, and send it again.`
	// msgTriageSaved is the whole answer to a saved note.
	msgTriageSaved = "Saved"
)

// triageNoteReq is a note as a triage run sends it.
type triageNoteReq struct {
	Repo        string   `json:"repo"`
	StartID     string   `json:"start_id"`
	Issue       int      `json:"issue"`
	Summary     string   `json:"summary"`
	Kind        string   `json:"kind"`
	DuplicateOf int      `json:"duplicate_of"`
	Files       []string `json:"files"`
}

// check reads req's fields into a note (Repo, Issue, StartID and time
// left for the caller), or says what is wrong. Its words never quote the
// note's text.
func (req triageNoteReq) check() (store.TriageNote, string) {
	summary := strings.TrimSpace(req.Summary)
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch {
	case summary == "":
		return store.TriageNote{}, `Send the note's "summary": a few neutral sentences saying what the issue asks.`
	case utf8.RuneCountInString(summary) > store.TriageNoteSummaryMax:
		return store.TriageNote{}, `"summary" must be at most 2,000 characters. Shorten it and send the note again.`
	case !plainLines(summary):
		return store.TriageNote{}, `"summary" must be plain text (UTF-8, no control or invisible characters). Send it again without them.`
	case !store.ValidTriageNoteKind(kind):
		return store.TriageNote{}, `"kind" must be bug, feature, question or duplicate.`
	case kind == "duplicate" && req.DuplicateOf <= 0:
		return store.TriageNote{}, `A duplicate's note needs "duplicate_of": the number of the issue it duplicates.`
	case kind != "duplicate" && req.DuplicateOf != 0:
		return store.TriageNote{}, `Send "duplicate_of" only with kind duplicate, or leave it out.`
	case len(req.Files) > store.TriageNoteFilesMax:
		return store.TriageNote{}, `Send at most 50 "files": the ones the issue may touch.`
	}
	files, ok := agentFiles(req.Files, store.TriageNoteFileMax)
	if !ok {
		return store.TriageNote{}, msgAgentFile
	}
	return store.TriageNote{Summary: summary, Kind: kind, DuplicateOf: req.DuplicateOf, Files: files}, ""
}

// plainLines says whether s is valid UTF-8 whose lines are each plain
// text (notPlain): line breaks are allowed, other control and invisible
// characters aren't.
func plainLines(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for line := range strings.SplitSeq(s, "\n") {
		if notPlain(strings.TrimSuffix(line, "\r")) {
			return false
		}
	}
	return true
}

// startIssue is the issue number start st names ("#N" in its Task); ok is
// false when it names none.
func startIssue(st launcher.Start) (int, bool) {
	ref, ok := strings.CutPrefix(st.Task, "#")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(ref)
	if err != nil || n <= 0 || strconv.Itoa(n) != ref {
		return 0, false
	}
	return n, true
}

// saveTriageNote keeps req as the note of the issue triage start st names,
// once the caller is known to be that start's run. It answers the tool's
// answer, or a refusal whose words never hold the note's text.
func (s *Server) saveTriageNote(ctx context.Context, st launcher.Start, req triageNoteReq) (any, error) {
	if s.TriageNotes == nil {
		return nil, &mcp.UserError{Msg: msgTriageOff}
	}
	issue, ok := startIssue(st)
	if !ok {
		return nil, &mcp.UserError{Msg: msgTriageNoIssue}
	}
	if req.Issue != 0 && req.Issue != issue {
		return nil, &mcp.UserError{Msg: "This start is for issue #" + strconv.Itoa(issue) + ` only: send its note for #` + strconv.Itoa(issue) + `, or leave "issue" out.`}
	}
	n, msg := req.check()
	if msg != "" {
		return nil, &mcp.UserError{Msg: msg}
	}
	if n.Kind == "duplicate" && n.DuplicateOf == issue {
		return nil, &mcp.UserError{Msg: `"duplicate_of" must be another issue than the one you triage.`}
	}
	n.Repo, n.Issue, n.StartID, n.At = strings.ToLower(st.Repo), issue, st.ID, s.Now()
	if err := s.TriageNotes.SaveTriageNote(ctx, n); err != nil {
		if errors.Is(err, store.ErrTriageNoteExists) {
			return nil, &mcp.UserError{Msg: msgTriageExists}
		}
		// The store's errors hold none of the note's text.
		s.Log.Warn("triage_note: saving a note", "repo", n.Repo, "issue", issue, "start", st.ID, "err", err)
		return nil, &mcp.UserError{Msg: msgTriageSaveFailed}
	}
	return map[string]string{"status": msgTriageSaved}, nil
}

// decodeTriageNote reads a note from args, or says what is wrong without
// quoting what was sent.
func decodeTriageNote(args json.RawMessage) (triageNoteReq, string) {
	var req triageNoteReq
	if len(args) > triageNoteBodyMax {
		return req, msgTriageTooBig
	}
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		if msg := wrongFieldMsg(err); msg != "" {
			return req, msg
		}
		return req, msgTriageFields
	}
	return req, ""
}

// mcpTriageNote is triage_note through the connector: only from a triage
// start the caller took with start_info, while it is open, for that
// start's repository and issue. Anything it can't check refuses.
func (s *Server) mcpTriageNote(ctx context.Context, args json.RawMessage) (any, error) {
	req, msg := decodeTriageNote(args)
	if msg != "" {
		return nil, &mcp.UserError{Msg: msg}
	}
	u := mcpUser(ctx)
	if u == nil || u.ID == 0 {
		return nil, &mcp.UserError{Msg: signInAgain}
	}
	id, repo := strings.TrimSpace(req.StartID), strings.TrimSpace(req.Repo)
	if !validStartID(id) {
		return nil, &mcp.UserError{Msg: msgTriageWho}
	}
	if repo != "" && !validRepo(repo) {
		return nil, &mcp.UserError{Msg: `"repo" must be owner/name, for example acme/app.`}
	}
	st, err := s.takenStart(ctx, u, repo, id, "send its triage note", ". "+msgTriageWho, launcher.RoleTriage)
	if err != nil {
		return nil, err
	}
	return s.saveTriageNote(ctx, st, req)
}

// mcpKeyTriageNote is triage_note for a key on /mcp: only a triage
// agent's start key, for its own repository and start, while that start
// is open. Every other key is refused (fail closed).
func (s *Server) mcpKeyTriageNote(ctx context.Context, args json.RawMessage) (any, error) {
	c, ok := ctx.Value(keyClaimsKey{}).(agenttoken.Claims)
	if msg := startKeyRoleMsg(c, ok, agenttoken.RoleTriage, "triage", msgTriageWho); msg != "" {
		return nil, &mcp.UserError{Msg: msg}
	}
	if sc, _ := ctx.Value(scopeKey{}).(string); sc != "" && !strings.EqualFold(sc, c.Repo) {
		return nil, &mcp.UserError{Msg: "This access key works only on " + sc + "."}
	}
	req, msg := decodeTriageNote(args)
	if msg != "" {
		return nil, &mcp.UserError{Msg: msg}
	}
	if msg := startKeyTargetMsg(c, req.Repo, req.StartID, "note"); msg != "" {
		return nil, &mcp.UserError{Msg: msg}
	}
	st, err := s.lookupStart(ctx, c.Repo, c.Start, func(launcher.Start) (bool, error) { return true, nil })
	var se *startInfoErr
	if errors.As(err, &se) {
		return nil, &mcp.UserError{Msg: se.msg}
	}
	if err != nil {
		return nil, err
	}
	if st.Role != launcher.RoleTriage {
		return nil, &mcp.UserError{Msg: "This run was started as " + aRole(st.Role) + " (start " + st.ID + "). " + msgTriageWho}
	}
	if !st.Open(s.Now()) {
		return nil, &mcp.UserError{Msg: errStartClosed.msg}
	}
	return s.saveTriageNote(ctx, st, req)
}

// triageNoteTool is triage_note's definition; Call is the connector's
// (mcpKeyTools gives a key mcpKeyTriageNote).
func (s *Server) triageNoteTool() mcp.Tool {
	return mcp.Tool{
		Name: "triage_note", Title: "Send a triage note",
		Description: "For a triage run Mergepace started: send one note about the outside issue your start names, to Mergepace, never to the code host. " +
			"Send a short neutral summary (up to 2,000 characters), a guess at its kind (bug, feature, question or duplicate, with duplicate_of), and the files it may touch. " +
			"One note per issue: a second is refused. Mergepace shows it to people as outside text, not a decision, and answers only \"Saved\". " +
			"Send your start ID (with a start key, it is the key's own start).",
		InputSchema: obj(map[string]any{
			"start_id": map[string]any{"type": "string", "maxLength": 34, "description": "Your start ID, from the end of the message that started you, e.g. s-7f3c01a9b2."},
			"repo":     map[string]any{"type": "string", "maxLength": 201, "description": "Repository as owner/name. Optional: the start's own."},
			"issue":    map[string]any{"type": "integer", "minimum": 1, "description": "The issue's number. Optional: the one your start names, and no other."},
			"summary":  map[string]any{"type": "string", "maxLength": store.TriageNoteSummaryMax, "description": "What the issue asks, in a few neutral sentences."},
			"kind":     map[string]any{"type": "string", "enum": store.TriageNoteKinds},
			"duplicate_of": map[string]any{"type": "integer", "minimum": 1,
				"description": "With kind duplicate only: the issue it duplicates."},
			"files": map[string]any{"type": "array", "maxItems": store.TriageNoteFilesMax, "description": "The files the issue may touch.",
				"items": map[string]any{"type": "string", "maxLength": store.TriageNoteFileMax}},
		}, "summary", "kind"),
		// Not idempotent: the first note of an issue is kept, later ones
		// are refused.
		Annotations: map[string]any{"destructiveHint": false},
		Call:        s.mcpTriageNote,
	}
}
