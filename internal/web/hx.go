package web

import (
	"bytes"
	"net/http"
)

// No reloads (#2971): a form keeps method="post" and its action, so it
// works without script (post, then redirect), and also gets hx-post with
// hx-target and hx-swap on the smallest block that changes. Its handler
// answers an htmx post with that block only (renderHX), errors included:
// htmx swaps in only a 2xx answer, so a problem is said inside the block.
// Moving between pages (the header's links and the repository's tabs) uses
// hx-boost instead: app.js sends those as plain page loads, so they get the
// whole page, as without script.

// isHX reports whether r asks for a part of a page: sent by htmx from one
// of this site's own pages. A request from another site (Sec-Fetch-Site
// cross-site) gets the whole page, as without script, and so does a
// boosted link (HX-Boosted), which swaps in a whole page.
func isHX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" &&
		r.Header.Get("HX-Boosted") != "true" &&
		r.Header.Get("Sec-Fetch-Site") != "cross-site"
}

// renderHX answers an htmx request (isHX) with the template block named
// block of page, rendered with data: 200 whatever happened (htmx drops
// other answers, so a problem goes in the block), never kept by the
// browser (no-store: it is the state just read, not a page to come back
// to). It reports false, and writes nothing, for any other request: the
// caller then answers with the whole page as without script.
func (s *Server) renderHX(w http.ResponseWriter, r *http.Request, page, block string, data any) bool {
	if !isHX(r) {
		return false
	}
	t := s.pageTemplates(page)
	if t == nil || t.Lookup(block) == nil {
		s.Log.Error("render", "page", page, "block", block, "err", "no such template block")
		http.Error(w, "Something went wrong on this page. Reload it.", http.StatusInternalServerError)
		return true
	}
	// Rendered first, so a template error doesn't swap in half a block.
	var b bytes.Buffer
	if err := t.ExecuteTemplate(&b, block, data); err != nil {
		s.Log.Error("render", "page", page, "block", block, "err", err)
		http.Error(w, "Something went wrong on this page. Reload it.", http.StatusInternalServerError)
		return true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b.Bytes())
	return true
}
