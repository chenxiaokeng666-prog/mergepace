package web

// Security findings (#5351, part 2 of #866; docs/design/launch/README.md,
// "A ready-made team", Security reviewer): a security reviewer run sends
// what it found with the security_finding tool or POST
// /api/v1/security-findings. Only a security start of the repository may:
// through the connector, the run that took the start with start_info,
// while it is open; with a key, a security reviewer's start key. The
// title and details are sealed with Launch.Sealer before they are kept,
// and go nowhere else: not in a log, an error, an event or the answer,
// which says only "Saved".

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/notify"
	"github.com/mergepace/mergepace/internal/orglimits"
	"github.com/mergepace/mergepace/internal/store"
)

// SecurityFindingStore keeps security findings (store.DB's).
type SecurityFindingStore interface {
	SaveSecurityFinding(ctx context.Context, f store.SecurityFinding) error
}

var _ SecurityFindingStore = (*store.DB)(nil)

// securityFindingBodyMax bounds a finding's request body: the details'
// 10,000 characters at up to 4 bytes each, with room for the rest.
const securityFindingBodyMax = 64 << 10

// The words of security_finding's answers.
const (
	// msgSecurityWho says who may send a finding, and what to do next.
	msgSecurityWho = "Only a security reviewer run Mergepace started sends security findings, with its own start ID (s-…, from the end of the message that started it). Without one, stop here."
	// msgSecurityOff is the answer when nothing can keep a finding.
	msgSecurityOff = "Security findings need Mergepace's database and its secret key (MERGEPACE_TOKEN_KEY), and this server lacks one. Stop here: nothing was saved."
	// msgSecuritySaveFailed is the answer when keeping one failed.
	msgSecuritySaveFailed = "Mergepace couldn't save the finding just now: nothing was saved. Try again in a minute."
	// msgSecurityFields is the answer to a body that isn't a finding.
	msgSecurityFields = "Send the finding as a JSON object: title, severity (low, medium, high or critical), files and details, and optionally repo and start_id."
	// msgSecurityTooBig is the answer to a body past securityFindingBodyMax.
	msgSecurityTooBig = `A finding is at most 64 KB: keep "details" to 10,000 characters and send it again.`
	// msgSecuritySaved is the whole answer to a saved finding.
	msgSecuritySaved = "Saved"
)

// securityFindingReq is a finding as a security reviewer run sends it.
type securityFindingReq struct {
	Repo     string   `json:"repo"`
	StartID  string   `json:"start_id"`
	Title    string   `json:"title"`
	Severity string   `json:"severity"`
	Files    []string `json:"files"`
	Details  string   `json:"details"`
}

// check reads req's fields into a finding (Repo, ID, sealed fields and
// time left for the caller), or says what is wrong. Its words never quote
// the finding's text.
func (req securityFindingReq) check() (title, details string, f store.SecurityFinding, msg string) {
	title, details = strings.TrimSpace(req.Title), strings.TrimSpace(req.Details)
	sev := strings.ToLower(strings.TrimSpace(req.Severity))
	switch {
	case title == "":
		return "", "", f, `Send the finding's "title": a few words saying what it is.`
	case utf8.RuneCountInString(title) > store.SecurityFindingTitleMax || notPlain(title) || strings.ContainsAny(title, "\r\n"):
		return "", "", f, `"title" must be one line of at most 200 characters.`
	case !store.ValidSecurityFindingSeverity(sev):
		return "", "", f, `"severity" must be low, medium, high or critical.`
	case utf8.RuneCountInString(details) > store.SecurityFindingDetailsMax:
		return "", "", f, `"details" must be at most 10,000 characters. Shorten them and send the finding again.`
	case !utf8.ValidString(details):
		return "", "", f, `"details" must be text (UTF-8).`
	case len(req.Files) > store.SecurityFindingFilesMax:
		return "", "", f, `Send at most 50 "files": the ones the finding is about.`
	}
	files, ok := agentFiles(req.Files, store.SecurityFindingFileMax)
	if !ok {
		return "", "", f, msgAgentFile
	}
	return title, details, store.SecurityFinding{Severity: sev, Files: files}, ""
}

// msgAgentFile is the answer to a file agentFiles refuses.
const msgAgentFile = `Each of "files" must be a file in the repository, 1 to 300 characters on one line.`

// agentFiles is the files a run sent with a finding or a note, trimmed,
// each once, in the order sent; ok is false when one is empty, longer than
// max bytes, or not plain text on one line.
func agentFiles(sent []string, max int) (files []string, ok bool) {
	files = make([]string, 0, len(sent))
	seen := map[string]bool{}
	for _, file := range sent {
		file = strings.TrimSpace(file)
		if file == "" || len(file) > max || notPlain(file) || strings.ContainsAny(file, "\r\n") {
			return nil, false
		}
		if !seen[file] {
			seen[file] = true
			files = append(files, file)
		}
	}
	return files, true
}

// saveSecurityFinding keeps req as a finding of repo, sent by security
// start startID, once the caller is known to be that start. It answers
// the HTTP status and either the answer or the refusal's words, which
// never hold the finding's text.
func (s *Server) saveSecurityFinding(ctx context.Context, repo, startID string, req securityFindingReq) (int, any, string) {
	if s.SecurityFindings == nil || s.Launch.Sealer == nil {
		return http.StatusServiceUnavailable, nil, msgSecurityOff
	}
	title, details, f, msg := req.check()
	if msg != "" {
		return http.StatusUnprocessableEntity, nil, msg
	}
	now := s.Now()
	f.ID, f.Repo, f.StartID, f.At = rand.Text(), strings.ToLower(repo), startID, now
	org := orglimits.OrgOf(repo)
	var err error
	if f.SealedTitle, err = s.Launch.Sealer.SealOrg(ctx, org, store.SecurityFindingSealID(f.ID, "title"), title); err == nil {
		f.SealedDetails, err = s.Launch.Sealer.SealOrg(ctx, org, store.SecurityFindingSealID(f.ID, "details"), details)
	}
	if err == nil {
		err = s.SecurityFindings.SaveSecurityFinding(ctx, f)
	}
	if err != nil {
		// The error is the sealer's or the database's: neither holds
		// the finding's text.
		s.Log.Warn("security_finding: saving a finding", "repo", repo, "start", startID, "err", err)
		return http.StatusServiceUnavailable, nil, msgSecuritySaveFailed
	}
	s.Events.Add(events.SecurityFindingEvent(f.Repo, f.Severity, now))
	s.notifySecurity(f.Repo, f.ID, now)
	return http.StatusCreated, map[string]string{"status": msgSecuritySaved}, ""
}

// decodeSecurityFinding reads a finding from r's JSON, or says what is
// wrong without quoting what was sent.
// A body past securityFindingBodyMax says so.
func decodeSecurityFinding(dec *json.Decoder) (securityFindingReq, string) {
	dec.DisallowUnknownFields()
	var req securityFindingReq
	if err := dec.Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return req, msgSecurityTooBig
		}
		if msg := wrongFieldMsg(err); msg != "" {
			return req, msg
		}
		return req, msgSecurityFields
	}
	return req, ""
}

// startKeyRoleMsg checks that a key (c, ok from its claims) is a start key
// of role, with its repository and start set, and otherwise returns the
// refusal's words: runName names the run the key must come from (e.g.
// "security reviewer"), who says which runs may send. It returns "" when
// the key may send. Anything else is refused (fail closed).
func startKeyRoleMsg(c agenttoken.Claims, ok bool, role, runName, who string) string {
	if ok && c.Kind == agenttoken.KindStart && c.Role == role && c.Repo != "" && c.Start != "" {
		return ""
	}
	if ok && c.Kind == agenttoken.KindStart && agenttoken.ValidRole(c.Role) {
		return "This is " + aRole(launcher.Role(c.Role)) + "'s start key. " + who
	}
	return "This key isn't a " + runName + " run's start key. " + who
}

// startKeyTargetMsg checks that the repo and start_id a start key's
// request sent, when sent, are the key's own, and otherwise returns the
// refusal's words; noun names what the key sends (e.g. "findings").
// It returns "" when they match or were left out.
func startKeyTargetMsg(c agenttoken.Claims, repo, startID, noun string) string {
	if repo = strings.TrimSpace(repo); repo != "" && !strings.EqualFold(repo, c.Repo) {
		return "This start key works only on " + c.Repo + ": send its " + noun + ` there, or leave "repo" out.`
	}
	if id := strings.TrimSpace(startID); id != "" && id != c.Start {
		return `"start_id" isn't this start key's start. Send your own start ID, or leave it out.`
	}
	return ""
}

// apiSecurityFinding is POST /api/v1/security-findings: a security
// reviewer's start key sends a finding of its own repository
// (securityFindingReq; repo and start_id may be left out, and must be the
// key's own when sent). Every other key is refused (fail closed).
func (s *Server) apiSecurityFinding(w http.ResponseWriter, r *http.Request) {
	c, ok := keyClaims(r)
	if msg := startKeyRoleMsg(c, ok, agenttoken.RoleSecurity, "security reviewer", msgSecurityWho); msg != "" {
		writeErr(w, http.StatusForbidden, msg)
		return
	}
	if !inScope(w, r, c.Repo) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, securityFindingBodyMax)
	req, msg := decodeSecurityFinding(json.NewDecoder(r.Body))
	if msg != "" {
		code := http.StatusBadRequest
		if msg == msgSecurityTooBig {
			code = http.StatusRequestEntityTooLarge
		}
		writeErr(w, code, msg)
		return
	}
	if msg := startKeyTargetMsg(c, req.Repo, req.StartID, "findings"); msg != "" {
		writeErr(w, http.StatusForbidden, msg)
		return
	}
	code, out, msg := s.saveSecurityFinding(r.Context(), c.Repo, c.Start, req)
	if msg != "" {
		writeErr(w, code, msg)
		return
	}
	writeJSON(w, code, out)
}

// mcpSecurityFinding is security_finding through the connector: only from
// a security start the caller took with start_info, while it is open, for
// that start's repository. Anything it can't check refuses.
func (s *Server) mcpSecurityFinding(ctx context.Context, args json.RawMessage) (any, error) {
	if len(args) > securityFindingBodyMax {
		return nil, &mcp.UserError{Msg: msgSecurityTooBig}
	}
	req, msg := decodeSecurityFinding(json.NewDecoder(strings.NewReader(string(args))))
	if msg != "" {
		return nil, &mcp.UserError{Msg: msg}
	}
	u := mcpUser(ctx)
	if u == nil || u.ID == 0 {
		return nil, &mcp.UserError{Msg: signInAgain}
	}
	id, repo := strings.TrimSpace(req.StartID), strings.TrimSpace(req.Repo)
	if !validStartID(id) {
		return nil, &mcp.UserError{Msg: msgSecurityWho}
	}
	if repo != "" && !validRepo(repo) {
		return nil, &mcp.UserError{Msg: `"repo" must be owner/name, for example acme/app.`}
	}
	st, err := s.takenStart(ctx, u, repo, id, "send its findings", ". "+msgSecurityWho, launcher.RoleSecurity)
	if err != nil {
		return nil, err
	}
	code, out, msg := s.saveSecurityFinding(ctx, st.Repo, st.ID, req)
	if code >= 400 {
		return nil, &mcp.UserError{Msg: msg}
	}
	return out, nil
}

// mcpKeySecurityFinding is security_finding for a key on /mcp: the API's
// POST, so the key is held to the same check.
func (s *Server) mcpKeySecurityFinding(ctx context.Context, args json.RawMessage) (any, error) {
	if len(args) > securityFindingBodyMax {
		return nil, &mcp.UserError{Msg: msgSecurityTooBig}
	}
	a, err := keyArgs(ctx, args, false)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(a)
	return s.keyCall(ctx, http.MethodPost, "/api/v1/security-findings", body, nil, s.apiSecurityFinding)
}

// securityFindingTool is security_finding's definition; Call is the
// connector's (mcpKeyTools gives a key mcpKeySecurityFinding).
func (s *Server) securityFindingTool() mcp.Tool {
	return mcp.Tool{
		Name: "security_finding", Title: "Send a security finding",
		Description: "For a security reviewer run Mergepace started: send one security finding to Mergepace, never to the code host. " +
			"Send its title, severity (low, medium, high or critical), the files it is about and the details (up to 10,000 characters). " +
			"Mergepace keeps it sealed, for the repository's admins only, and answers only \"Saved\". Send your start ID (with a start key, it is the key's own start).",
		InputSchema: obj(map[string]any{
			"start_id": map[string]any{"type": "string", "maxLength": 34, "description": "Your start ID, from the end of the message that started you, e.g. s-7f3c01a9b2."},
			"repo":     map[string]any{"type": "string", "maxLength": 201, "description": "Repository as owner/name. Optional: the start's own."},
			"title":    map[string]any{"type": "string", "maxLength": store.SecurityFindingTitleMax, "description": "What the finding is, in a few words, on one line."},
			"severity": map[string]any{"type": "string", "enum": store.SecurityFindingSeverities},
			"files": map[string]any{"type": "array", "maxItems": store.SecurityFindingFilesMax, "description": "The files the finding is about.",
				"items": map[string]any{"type": "string", "maxLength": store.SecurityFindingFileMax}},
			"details": map[string]any{"type": "string", "maxLength": store.SecurityFindingDetailsMax, "description": "What is wrong, where, and how it could be used or fixed."},
		}, "title", "severity"),
		// Not idempotent: each call keeps a finding.
		Annotations: map[string]any{"destructiveHint": false},
		Call:        s.mcpSecurityFinding,
	}
}

// notifySecurity tells repo's admins, and nobody else, that finding id
// came at at (#5352): "Security finding in <repo>: open Mergepace",
// leading to the Security page, never its title or details
// (notify.SecurityFinding). Who is an admin is asked now. The finding's
// call waits at most looserDeliverTimeout for it; on a timeout the finding
// stays saved and the notice is lost, with a log line.
func (s *Server) notifySecurity(repo, id string, at time.Time) {
	if s.Notify == nil {
		return
	}
	d, ok := notify.SecurityFinding(repo, id, at, s.notifyLinks())
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), looserDeliverTimeout)
	defer cancel()
	if _, err := notify.Deliver(ctx, s.Notify, d, notify.Recipients{Access: s.notifyAccess, Away: s.notifyAway}, at); err != nil {
		s.notifyErr("delivering", err)
	}
}
