// Package site holds the static website for mergepace.com (docs/website.md).
// This test only guards the files: the page loads nothing from other sites
// and every file it loads is here.
package site

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// loads matches what a page fetches by itself: src= attributes, <link href=>
// and CSS url(…) / @import. Plain <a href> links are what people click, not loads.
var (
	srcAttr  = regexp.MustCompile(`\bsrc="([^"]*)"`)
	linkTag  = regexp.MustCompile(`<link\b[^>]*\bhref="([^"]*)"`)
	cssURL   = regexp.MustCompile(`url\(\s*['"]?([^'")]*)`)
	cssImprt = regexp.MustCompile(`@import\s+['"]([^'"]*)`)
)

// pages are the site's HTML pages.
var pages = []string{"index.html", "compare.html", "quickstart.html", "404.html"}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

func TestPageLoadsOnlyItsOwnFiles(t *testing.T) {
	for _, page := range pages {
		checkLoads(t, page)
	}
}

// checkLoads fails if the page (and the stylesheet it uses) loads anything
// from outside site/ or from another site.
func checkLoads(t *testing.T, page string) {
	t.Helper()
	html := read(t, page)
	css := read(t, "style.css")
	if strings.Contains(strings.ToLower(html), "<script") {
		t.Errorf("%s has a script: the page runs no scripts", page)
	}
	var loads []string
	for _, re := range []*regexp.Regexp{srcAttr, linkTag} {
		for _, m := range re.FindAllStringSubmatch(html, -1) {
			loads = append(loads, m[1])
		}
	}
	for _, re := range []*regexp.Regexp{cssURL, cssImprt} {
		for _, m := range re.FindAllStringSubmatch(css, -1) {
			loads = append(loads, m[1])
		}
	}
	if len(loads) == 0 {
		t.Fatal("found nothing the page loads; the patterns are out of date")
	}
	for _, u := range loads {
		// 404.html is served at any path, so it names its files from the
		// site's root ("/style.css"); still only files in site/.
		if strings.Contains(u, ":") || strings.HasPrefix(u, "//") || strings.Contains(u, "..") {
			t.Errorf("the page loads %q: only files in site/ are allowed", u)
			continue
		}
		if _, err := os.Stat(strings.TrimPrefix(u, "/")); err != nil || u == "/" || u == "" {
			t.Errorf("the page loads %q, which isn't in site/", u)
		}
	}
}

func TestComparePageIsLinked(t *testing.T) {
	if !strings.Contains(read(t, "index.html"), `href="compare.html"`) {
		t.Error("index.html does not link to compare.html")
	}
	compare := read(t, "compare.html")
	for _, want := range []string{`<html lang="en">`, `name="viewport"`, `<main id="main">`, `<h1 id="compare">`} {
		if !strings.Contains(compare, want) {
			t.Errorf("compare.html lacks %s", want)
		}
	}
}

func TestPageBasics(t *testing.T) {
	html := read(t, "index.html")
	for _, want := range []string{
		`<html lang="en">`,
		`name="viewport"`,
		`<main id="main">`,
		`class="skip" href="#main"`,
		`href="https://app.mergepace.com/login">Sign in</a>`,
		`href="https://app.mergepace.com/login">Get started with GitHub</a>`,
		`href="#how">See how it works</a>`,
		`Reads your repositories and changes nothing until you say so.`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
	if h := read(t, "_headers"); !strings.Contains(h, "default-src 'none'") {
		t.Error("_headers must keep the policy that blocks loads from other sites")
	}
}

// Cloudflare Pages answers unknown paths with 404.html and a 404 status;
// without it, every path answers the home page with 200.
func TestSiteFiles(t *testing.T) {
	for _, name := range []string{"404.html", "robots.txt", "sitemap.xml", "favicon.svg", "_headers"} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("site/%s is missing", name)
		}
	}
	notFound := read(t, "404.html")
	for _, want := range []string{`<html lang="en">`, `name="viewport"`, `<main id="main">`, `<meta name="robots" content="noindex">`, `href="/">`, `href="/style.css"`} {
		if !strings.Contains(notFound, want) {
			t.Errorf("404.html lacks %s", want)
		}
	}
	if robots := read(t, "robots.txt"); !strings.Contains(robots, "Sitemap: https://mergepace.com/sitemap.xml") {
		t.Error("robots.txt doesn't name the sitemap")
	}
	// The sitemap lists the pages that exist, and only those.
	sitemap := read(t, "sitemap.xml")
	locs := regexp.MustCompile(`<loc>https://mergepace\.com/([^<]*)</loc>`).FindAllStringSubmatch(sitemap, -1)
	if len(locs) != 3 {
		t.Fatalf("sitemap.xml lists %d pages, want index, compare and quickstart: %s", len(locs), sitemap)
	}
	for _, m := range locs {
		file := m[1] + ".html"
		if m[1] == "" {
			file = "index.html"
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("sitemap.xml lists /%s, but site/%s doesn't exist", m[1], file)
		}
	}
}

func TestEveryPageHasTheIcon(t *testing.T) {
	icon := regexp.MustCompile(`<link rel="icon" href="/?favicon\.svg" type="image/svg\+xml">`)
	for _, page := range pages {
		if !icon.MatchString(read(t, page)) {
			t.Errorf("%s has no icon link to favicon.svg", page)
		}
	}
}

// The pages people share show a title, a description and the address.
func TestShareTags(t *testing.T) {
	for page, url := range map[string]string{"index.html": "https://mergepace.com/", "compare.html": "https://mergepace.com/compare", "quickstart.html": "https://mergepace.com/quickstart"} {
		html := read(t, page)
		for _, want := range []string{
			`<meta property="og:title" content="`,
			`<meta property="og:description" content="`,
			`<meta property="og:url" content="` + url + `">`,
			`<meta property="og:type" content="website">`,
			`<meta name="twitter:card" content="summary">`,
			`<meta name="twitter:title" content="`,
			`<meta name="twitter:description" content="`,
		} {
			if !strings.Contains(html, want) {
				t.Errorf("%s lacks %s", page, want)
			}
		}
		if strings.Contains(html, `content=""`) {
			t.Errorf("%s has an empty meta tag", page)
		}
	}
}

// The site's policy stays as strict: nothing from other sites, no scripts.
func TestHeadersKeepTheirPolicy(t *testing.T) {
	h := read(t, "_headers")
	const csp = "Content-Security-Policy: default-src 'none'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	for _, want := range []string{csp, "X-Content-Type-Options: nosniff", "Referrer-Policy: strict-origin-when-cross-origin"} {
		if !strings.Contains(h, want) {
			t.Errorf("_headers lacks %q", want)
		}
	}
}

// Each page has one kind of filled button, Get started with GitHub (the
// home page repeats it at the end); the others are outlined or links.
func TestOneFilledButtonPerPage(t *testing.T) {
	btn := regexp.MustCompile(`<a class="btn( [^"]*)?"`)
	for _, page := range pages {
		html := read(t, page)
		filled := 0
		for _, m := range btn.FindAllStringSubmatch(html, -1) {
			if !strings.Contains(m[1], "btn-outline") {
				filled++
			}
		}
		if page == "404.html" {
			if filled != 1 {
				t.Errorf("%s has %d filled buttons, want 1", page, filled)
			}
			continue
		}
		get := strings.Count(html, `<a class="btn" href="https://app.mergepace.com/login">Get started with GitHub</a>`)
		if filled == 0 || filled != get {
			t.Errorf("%s: %d filled buttons, %d of them Get started with GitHub; all must be", page, filled, get)
		}
		if (page == "compare.html" || page == "quickstart.html") && filled != 1 {
			t.Errorf("%s has %d filled buttons, want 1", page, filled)
		}
	}
}

// Compare ends with the button and a way back to how it works, and its
// header marks the current page.
func TestCompareNextStep(t *testing.T) {
	c := read(t, "compare.html")
	for _, want := range []string{
		`aria-current="page">Compare</a>`,
		`href="https://app.mergepace.com/login">Get started with GitHub</a>`,
		`href="index.html#how">See how it works</a>`,
	} {
		if !strings.Contains(c, want) {
			t.Errorf("compare.html lacks %s", want)
		}
	}
	if !strings.Contains(read(t, "index.html"), `id="how"`) {
		t.Error("index.html has no #how section to link to")
	}
}

// On a phone the header is the logo and one button.
func TestPhoneHeaderRule(t *testing.T) {
	css := read(t, "style.css")
	for _, want := range []string{"@media (max-width: 480px)", ".top .btn-wide", ".top .btn-narrow { display: inline-flex; }"} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css lacks %q", want)
		}
	}
	for _, page := range []string{"index.html", "compare.html", "quickstart.html"} {
		if !strings.Contains(read(t, page), `btn-narrow" href="https://app.mergepace.com/login">Get started</a>`) {
			t.Errorf("%s has no phone Get started button in the header", page)
		}
	}
}

// The home page says what the app does in plain words, shows a picture of
// it, and names the docs as Help.
func TestHomePlainWordsAndPicture(t *testing.T) {
	html := read(t, "index.html")
	if !strings.Contains(html, `<h1 id="what">Run several AI coding agents on one codebase without them breaking each other's work</h1>`) {
		t.Error("index.html lacks the outcome headline")
	}
	if !strings.Contains(html, `<p class="eyebrow">The traffic layer for coding agents</p>`) {
		t.Error("index.html lacks the traffic layer line above the headline")
	}
	// Terms the visitor can't picture, gone from the home page.
	for _, term := range []string{"signed webhook", "worker computer", "light, standard or strong", "test runs cancelled"} {
		if strings.Contains(strings.ToLower(html), term) {
			t.Errorf("index.html still says %q", term)
		}
	}
	if regexp.MustCompile(`\bCI\b`).MatchString(html) {
		t.Error("index.html says CI; say it in plain words about tests")
	}
	if n := strings.Count(strings.ToLower(html), "traffic layer"); n != 1 {
		t.Errorf("index.html says %q %d times, want 1 (the small line above the headline)", "traffic layer", n)
	}
	if !strings.Contains(html, `<img src="today.svg" `) {
		t.Error("index.html has no picture of the app")
	}
	if !strings.Contains(html, `href="https://app.mergepace.com/docs/how-to/webhook">How to connect other agents and tools</a>`) {
		t.Error("index.html lacks the link to the docs for connecting agents")
	}
	for _, page := range []string{"index.html", "compare.html", "404.html"} {
		if strings.Contains(read(t, page), ">Docs<") {
			t.Errorf("%s still labels the docs link Docs; it says Help", page)
		}
	}
	for _, page := range []string{"index.html", "compare.html", "quickstart.html"} {
		if n := strings.Count(read(t, page), `href="https://app.mergepace.com/docs">Help</a>`); n != 3 {
			t.Errorf("%s has %d Help links, want 3 (phone menu, header and footer)", page, n)
		}
	}
}

// today.svg is the picture under the hero: no script, no link to another
// site, and only example rows.
func TestTodayPicture(t *testing.T) {
	svg := read(t, "today.svg")
	if strings.Contains(strings.ToLower(svg), "<script") {
		t.Error("today.svg has a script")
	}
	if regexp.MustCompile(`(href|src)="https?:`).MatchString(svg) {
		t.Error("today.svg links to another site")
	}
	if !strings.Contains(svg, "Example:") {
		t.Error("today.svg has no example rows marked as examples")
	}
	for _, want := range []string{"Needs you", "Working now", "Pull requests on their way"} {
		if !strings.Contains(svg, want) {
			t.Errorf("today.svg lacks the %q heading", want)
		}
	}
	alt := regexp.MustCompile(`<img src="today\.svg"[^>]*\balt="([^"]+)"`).FindStringSubmatch(read(t, "index.html"))
	if alt == nil || strings.TrimSpace(alt[1]) == "" {
		t.Error("index.html shows today.svg without alt text")
	}
	if !strings.Contains(read(t, "index.html"), "<figcaption>After you sign in: one page shows what needs you") {
		t.Error("index.html lacks the caption under the picture")
	}
}

// The Quick start has the same steps as the guide and Setup, including the
// button that lets agents start, and says what Add an agent asks for.
func TestQuickstartMatchesSetup(t *testing.T) {
	t.Parallel()
	html := read(t, "quickstart.html")
	for _, want := range []string{
		"Let agents take tasks now", "Watch only", "Seven steps",
		"Check setup", "Set merge rules", "Fire URL", "Token",
		"Normal: 8 agents at once, 2 reviewers, 24 agent starts a day",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("quickstart.html lacks %q", want)
		}
	}
	if strings.Contains(html, "one line") {
		t.Error("quickstart.html still says Add an agent shows one line")
	}
}

// Every page names a picture for shared links, and the file is in site/.
func TestSharePicture(t *testing.T) {
	const url = "https://mergepace.com/logo.png"
	if _, err := os.Stat("logo.png"); err != nil {
		t.Fatalf("logo.png: %v", err)
	}
	for _, page := range pages {
		html := read(t, page)
		for _, want := range []string{`<meta property="og:image" content="` + url + `">`, `<meta name="twitter:image" content="` + url + `">`} {
			if !strings.Contains(html, want) {
				t.Errorf("%s lacks %s", page, want)
			}
		}
	}
}

// On a phone the top links sit behind a menu button that needs no script.
func TestPhoneMenu(t *testing.T) {
	css := read(t, "style.css")
	for _, want := range []string{".menu { display: none;", ".menu { display: block; }"} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css lacks %q", want)
		}
	}
	for _, page := range []string{"index.html", "compare.html", "quickstart.html"} {
		html := read(t, page)
		i := strings.Index(html, `<details class="menu">`)
		if i < 0 {
			t.Errorf("%s has no phone menu", page)
			continue
		}
		menu := html[i : i+strings.Index(html[i:], "</details>")]
		for _, want := range []string{`href="quickstart.html">Quick start`, `href="compare.html">Compare`, `href="https://app.mergepace.com/docs">Help`} {
			if !strings.Contains(menu, want) {
				t.Errorf("%s: the menu lacks %s", page, want)
			}
		}
	}
}

// Compare shows what each tool does as a table.
func TestCompareTable(t *testing.T) {
	html := read(t, "compare.html")
	for _, want := range []string{`<table class="compare">`, `>Mergepace</th>`, `>Merge queue</th>`, `>Agent orchestrator</th>`} {
		if !strings.Contains(html, want) {
			t.Errorf("compare.html lacks %s", want)
		}
	}
}

// TestDocsLinksExistAndKeepsIsAnswered checks every app docs link on the
// site points to a page in docs/guide, and that each page saying "free
// during the beta" also links what Mergepace keeps.
func TestDocsLinksExistAndKeepsIsAnswered(t *testing.T) {
	t.Parallel()
	re := regexp.MustCompile(`https://app\.mergepace\.com/docs/([a-z0-9/-]+)`)
	for _, page := range []string{"index.html", "compare.html", "quickstart.html"} {
		html := read(t, page)
		for _, m := range re.FindAllStringSubmatch(html, -1) {
			if _, err := os.Stat(filepath.Join("..", "docs", "guide", m[1]+".md")); err != nil {
				t.Errorf("%s links /docs/%s, which has no page in docs/guide", page, m[1])
			}
		}
		if strings.Contains(html, "free during the beta") && !strings.Contains(html, "app.mergepace.com/docs/what-mergepace-keeps") {
			t.Errorf("%s says free during the beta but does not link what Mergepace keeps", page)
		}
	}
	if !strings.Contains(read(t, "index.html"), "What does it cost?") {
		t.Error("index.html lacks the cost answer")
	}
}
