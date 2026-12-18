package web

import "net/http"

// Folds that start closed on the Rules page fill when they are opened
// (#6056), through the shared "lazyfold" (layout.html; Team's folds use it
// too, teamparts.go). The page carries a placeholder; opening the fold asks
// GET /r/{owner}/{name}/rules/fold?part=<name> for the body, built from the
// same page data and the same template block the page would have used, read
// fresh. A save, or the address (?open=<name>), names a fold open and then
// its body is in the page.
//
// Only folds with a form of their own are lazy. The settings under "How work
// is handed out" are not: the page's one Save reads all their fields, so a
// field that was never drawn would be saved as empty.
//
// To make another fold lazy, add its name here, put its body in a block of
// its own ("rules-part-<name>" in rules.html) and wrap it in "lazyfold".
var rulesFolds = map[string]string{
	"agent-rules": "rules-part-agent-rules",
	"no-tests":    "rules-part-no-tests",
	"tasks":       "rules-part-tasks",
	"ci-statuses": "rules-part-ci-statuses",
}

// rulesPartBlock is the block of the fold the request asks for
// (GET …/rules/fold?part=), or "" for any other request.
func rulesPartBlock(r *http.Request) string {
	if r.Method != http.MethodGet || r.PathValue("owner") == "" || r.URL.Path != "/r/"+r.PathValue("owner")+"/"+r.PathValue("name")+"/rules/fold" {
		return ""
	}
	return rulesFolds[r.URL.Query().Get("part")]
}

// rulesFoldPart is GET /r/{owner}/{name}/rules/fold?part=<name>: the body of
// one closed fold, asked for when it is opened. Whoever may open the Rules
// page may open it (pathRepo); without htmx the person goes to the page with
// the fold open. The page is built as for a load, with the fold named open.
func (s *Server) rulesFoldPart(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.pathRepo(w, r)
	if !ok {
		return
	}
	part := r.URL.Query().Get("part")
	if _, known := rulesFolds[part]; !known {
		http.Error(w, "No such part of the Rules page. Open it from the page.", http.StatusNotFound)
		return
	}
	if !isHX(r) {
		http.Redirect(w, r, repoPath(repo)+"/rules?open="+part, http.StatusSeeOther)
		return
	}
	s.rulesPageWith(w, r, "")
}

// moreLoaded is mergeForm.Jump when More stays closed but its contents are in
// the page: any load but the plain one (a save, a saved line, a link with a
// part named) draws them, as the page always did, so what a save says is
// there. Only the plain load leaves them out (#6056).
const moreLoaded = "loaded"

// onlyRefresh says the address has nothing but the page's own refresh count.
func onlyRefresh(r *http.Request) bool {
	q := r.URL.Query()
	q.Del("refreshed")
	return len(q) == 0
}

// moreJump is ?open= (and the fold's id suffix) for Rules › More: a closed
// More isn't in the page, it fills when it is opened (#6056, the shared
// "lazyfold" of #6055). ?open=more draws it in the page, which is also what
// a person without script gets from "Show it".
const moreJump = "more"

// rulesMorePart is GET /r/{owner}/{name}/rules/more: what Rules › More holds,
// asked for when the fold is opened. It is the Rules page built as always
// (renderRules reads fresh facts for it) and answers only that part, so what
// the part shows and what a save sends are the page's own. Without htmx it
// goes to the page with More open.
func (s *Server) rulesMorePart(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.pathRepo(w, r)
	if !ok {
		return
	}
	if !isHX(r) {
		http.Redirect(w, r, repoPath(repo)+"/rules?open="+moreJump+"#more-settings", http.StatusSeeOther)
		return
	}
	s.rulesPageWith(w, r, "")
}

// isRulesMorePart says r asks for the More part alone (rulesMorePart).
func isRulesMorePart(r *http.Request) bool {
	return r.Method == http.MethodGet && isHX(r) && r.URL.Path == repoPath(r.PathValue("owner")+"/"+r.PathValue("name"))+"/rules/more"
}
