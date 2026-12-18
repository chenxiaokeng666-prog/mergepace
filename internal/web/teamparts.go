package web

import (
	"html/template"
	"net/http"
)

// Folds that start closed on the Team page fill when they are opened
// (#6055). The page carries a placeholder (the "lazyfold" template in
// layout.html); opening the fold asks teamFoldPart for the body, built
// from the same data and block the page would have used. A save or the
// address (?open=<id>) names a fold open, and then its body is in the
// page. To make another fold lazy, add its id here, put its body in a
// block of its own, and wrap it in "lazyfold" with lazyBody.
type teamFold struct {
	block string                                        // the block that is the fold's body, in the agents templates
	fill  func(s *Server, r *http.Request, d *pageData) // reads what the body shows
}

var teamFolds = map[string]teamFold{
	"paused-agents": {"pausedbody", (*Server).fillTeamRows},
	"older-agents":  {"olderbody", (*Server).fillTeamRows},
}

// fillTeamRows fills the agents' rows: what the Paused and Older folds show.
func (s *Server) fillTeamRows(r *http.Request, d *pageData) { s.agentsListData(r, d) }

// lazyBody is a fold's body when it is open, and nothing while it is
// closed, so a closed fold costs no rendering. page is the template page
// the block is in ("agents", "rules").
func (s *Server) lazyBody(page string, open bool, block string, data any) (template.HTML, error) {
	if !open {
		return "", nil
	}
	return s.partial(page, block, data)
}

// teamFoldPart is GET /r/{owner}/{name}/team/fold?part=<id>: the body of one
// closed fold, asked for when it is opened. Whoever may open the page may
// open it (pathRepo); without htmx it goes to the page with the fold open.
func (s *Server) teamFoldPart(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.pathRepo(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("part")
	f, known := teamFolds[id]
	if !known {
		http.Error(w, "No such part of the Team page. Open it from the page.", http.StatusNotFound)
		return
	}
	if !isHX(r) {
		http.Redirect(w, r, teamPath(repo)+"?open="+id+"#"+id, http.StatusSeeOther)
		return
	}
	d := pageData{Repo: repo, Tab: tabAgents}
	f.fill(s, r, &d)
	s.renderHX(w, r, "agents", f.block, d)
}
