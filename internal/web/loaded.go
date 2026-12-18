package web

import (
	"net/http"
	"time"

	"gopkg.in/yaml.v3"
)

// SettingsFile says which settings file the server read at start, for the
// "Loaded rules" page (loaded.go). The zero value means "not told": the
// page says no file was read.
type SettingsFile struct {
	Path   string    // the path looked at
	Found  bool      // whether a file was there and read
	ReadAt time.Time // when it was read
	Hash   string    // SHA-256 of its contents, hex (only the first 12 characters are shown)
}

// loadedView is the page's content.
type loadedView struct {
	Repo     string
	File     SettingsFile
	Short    string // the first 12 characters of the hash
	ReadAt   string
	Rules    string // the merge rules in force, as YAML
	From     string // where they come from, in words
	Problem  string
	Settings bool // this server keeps saved settings
}

// loadedPage is GET /r/{owner}/{name}/rules/loaded: which settings file the
// server read, and the merge rules this repository's decisions use now.
// Read-only, with the Rules page's access (pathRepo).
func (s *Server) loadedPage(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.pathRepo(w, r)
	if !ok {
		return
	}
	v := &loadedView{Repo: repo, File: s.SettingsFile, Settings: s.Settings != nil}
	if v.File.Found {
		v.Short = v.File.Hash
		if len(v.Short) > 12 {
			v.Short = v.Short[:12]
		}
		if !v.File.ReadAt.IsZero() {
			v.ReadAt = v.File.ReadAt.UTC().Format("2006-01-02 15:04 UTC")
		}
	}
	cfg, err := s.repoConfigChecked(r.Context(), repo)
	if err != nil {
		v.Problem = "Mergepace can't read this repository's rules right now. Reload in a minute."
	} else {
		cfg.Merge = s.policyWithFound(r.Context(), repo, cfg.Merge)
		if b, err := yaml.Marshal(map[string]any{"merge": cfg.Merge}); err != nil {
			v.Problem = "Mergepace can't show these rules as text. Open the Rules page to read them."
		} else {
			v.Rules = string(b)
		}
		v.From = s.mergeRulesFrom(repo)
	}
	s.render(w, "loaded", "layout.html", s.page(r, pageData{Title: "Loaded rules for " + repo, Repo: repo, Repos: s.myRepos(r),
		Tab: tabRules, Loaded: v}))
}

// mergeRulesFrom says where the repository's merge rules come from: its
// saved settings when they set rules, else the server's file (or the
// built-in defaults when no file was read).
func (s *Server) mergeRulesFrom(repo string) string {
	if s.Settings != nil {
		if st, ok := s.Settings.Get(repo); ok && st.Merge != nil {
			return "This repository's saved settings (the Rules page)."
		}
	}
	if s.SettingsFile.Found {
		return "The server's settings file."
	}
	return "The built-in defaults."
}
