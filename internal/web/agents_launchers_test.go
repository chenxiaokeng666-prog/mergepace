package web

import (
	"html"
	"os"
	"regexp"
	"strings"
	"testing"
	"text/template"

	"github.com/mergepace/mergepace/internal/launcher"
)

// #5641: each row under "How agents start" says which launcher it is (its
// kind and where it runs) with the role and size under it, and a launcher
// that matches an earlier one is flagged.
func TestAgentsLauncherRowsTitleAndDuplicate(t *testing.T) {
	t.Parallel()
	site, _, db, browser, _ := runsAsSite(t)
	db.saved["l-4"] = launcher.Launcher{ID: "l-4", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task",
		Role: launcher.RoleReviewer, Tier: "standard"}
	_, body := get(t, browser, site.URL+"/r/acme/app/team")
	page := html.UnescapeString(body)
	_, rows, ok := strings.Cut(page, `id="how-agents-start"`)
	if !ok {
		t.Fatalf("no How agents start card\n%s", body)
	}
	const same = "Same as "
	if n := strings.Count(rows, same); n != 1 {
		t.Fatalf("%d duplicate notes, want 1 (l-4 matches l-1)\n%s", n, rows)
	}
	if !strings.Contains(rows, "Reviewer · standard") || !strings.Contains(rows, "Reviewer · strong") {
		t.Errorf("rows lost their role and size\n%s", rows)
	}
}

// launcherTitle names a launcher by its kind and the host it runs at.
func TestLauncherTitle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, addr, want string }{
		{"Webhook", "https://ci.example.com/hook", "Webhook at ci.example.com"},
		{"Claude Code", "", "Claude Code"},
		{"", "https://x.example", ""},
	} {
		if got := launcherTitle(c.kind, c.addr); got != c.want {
			t.Errorf("launcherTitle(%q, %q) = %q, want %q", c.kind, c.addr, got, c.want)
		}
	}
}

// sameLauncher flags the second launcher of one kind, roles and size only.
func TestSameLauncher(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	a := launcher.Launcher{Kind: "webhook", Role: launcher.RoleBuilder}
	if got := sameLauncher(seen, a, "Webhook at a.example"); got != "" {
		t.Errorf("first launcher flagged: %q", got)
	}
	if got := sameLauncher(seen, a, "Webhook at b.example"); !strings.HasPrefix(got, "Same as Webhook at a.example") {
		t.Errorf("duplicate note = %q", got)
	}
	b := a
	b.Tier = "strong"
	if got := sameLauncher(seen, b, "Webhook at c.example"); got != "" {
		t.Errorf("another size flagged: %q", got)
	}
}

// #5641: "Runs that did nothing" links to the suggestion's own page when
// there is one, and keeps the Report link either way.
func TestRunsThatDidNothingLinksToWhatToChange(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("templates/agents.html")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^.*Runs that did nothing:.*$`).Find(src)
	if line == nil {
		t.Fatal("no Runs that did nothing line")
	}
	tmpl := template.Must(template.New("idle").Parse(string(line)))
	for link, want := range map[string]bool{"/r/acme/app/rules#handout": true, "": false} {
		var out strings.Builder
		d := map[string]any{"AgentsIdleShow": true, "AgentsIdle": 5, "AgentsIdleDays": 7, "AgentsIdleLink": link, "Repo": "acme/app"}
		if err := tmpl.Execute(&out, d); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		if has := strings.Contains(got, `href="`+link+`"`) && link != ""; has != want {
			t.Errorf("link %q: page %q", link, got)
		}
		if !strings.Contains(got, "/r/acme/app/report?days=7") {
			t.Errorf("the Report link is gone: %q", got)
		}
	}
}
