package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/usage"
)

// Usage on All repositories (usage design, "Screens", U16): the fifth
// total "Usage, last 7 days", each group's usage in its header and the
// "Usage per merged" column, from the daily rollups (usage_daily). Filled
// per person after the rows are built (withUsage), never in the rows kept
// for every visit, and summed over the repositories whose usage the person
// may see ("Who sees usage").

// OrgUsageReader reads repositories' daily usage (store.DB.UsageDays). The
// store of usage reports implements it when the server has a database
// (Server.Usage, else the launcher store); without one, All repositories
// shows no usage.
type OrgUsageReader interface {
	// UsageDays reads repos' days from from to to (UTC dates, both
	// included).
	UsageDays(ctx context.Context, repos []string, from, to time.Time) ([]store.UsageDay, error)
}

// orgUsageReader is the store reading daily usage, or nil.
func (s *Server) orgUsageReader() OrgUsageReader {
	if r, ok := s.Usage.(OrgUsageReader); ok {
		return r
	}
	r, _ := s.Launch.Store.(OrgUsageReader)
	return r
}

// orgUsageWithin bounds one read of the usage rows: a page shows "—"
// rather than wait.
const orgUsageWithin = 2 * time.Second

// usageShown reports whether the person on r may see repo's usage, as the
// usage design's "Who sees usage": a private repository's usage is for
// anyone who can see it, a public one's for people with write access.
// Both come from the repository list sign-in already read (no call to the
// code host); a repository that list doesn't say is private counts as
// public (fail closed). Without sign-in, whoever runs the server, as the
// Setup page.
func (s *Server) usageShown(r *http.Request, repo string) bool {
	if s.Auth == nil {
		return true
	}
	return s.Auth.CanSeePrivate(r, repo) || s.Auth.CanWrite(r, repo)
}

// orgRepoUsage is one repository's usage over the period.
type orgRepoUsage struct {
	usage    float64
	reported bool // some run reported usage
	rows     bool // any rollup row at all
	cover    usage.Coverage
}

// withUsage fills d's usage for the person on r: the total, each group's
// part of its header, and the "Usage per merged" cells. Without a store of
// usage it shows none of them.
func (s *Server) withUsage(ctx context.Context, r *http.Request, d *orgData) {
	rd := s.orgUsageReader()
	if rd == nil {
		return
	}
	shown, ok := s.fillUsage(ctx, d, rd, func(repo string) bool { return s.usageShown(r, repo) })
	if !ok {
		return
	}
	viewers := map[string]budgetViewer{}
	s.withBudgets(ctx, d, shown, s.orgBudgetReader(), func(repo string, ref levels.Ref) bool {
		// One viewer per owner: an organization's or a project's budget is
		// its admins' to see, asked once per owner (budgetViewerFor).
		owner, _, _ := strings.Cut(strings.ToLower(repo), "/")
		v, seen := viewers[owner]
		if !seen {
			v = s.budgetViewerFor(r, repo)
			viewers[owner] = v
		}
		return v.sees(ref)
	})
}

// fillUsage is withUsage with the reader rd and who may see each
// repository's usage (mayShow) given. It returns the repositories whose
// usage is shown, and whether their usage was read.
func (s *Server) fillUsage(ctx context.Context, d *orgData, rd OrgUsageReader, mayShow func(repo string) bool) ([]string, bool) {
	var shown []string
	hidden := false
	each := func(f func(row *orgRow)) {
		for i := range d.Groups {
			for j := range d.Groups[i].Rows {
				f(&d.Groups[i].Rows[j])
			}
		}
	}
	each(func(row *orgRow) {
		if mayShow(row.Name) {
			shown = append(shown, row.Name)
		} else {
			hidden = true
		}
	})
	by, ok := s.orgUsageOf(ctx, rd, shown)
	d.Usage = orgUsageTotal(shown, by, ok)
	d.Usage.Hidden = hidden
	isShown := map[string]bool{}
	for _, n := range shown {
		isShown[strings.ToLower(n)] = true
	}
	each(func(row *orgRow) {
		row.UsagePerMerged = goingNone
		if u, has := by[strings.ToLower(row.Name)]; isShown[strings.ToLower(row.Name)] && ok {
			row.UsagePerMerged = orgUsageCell(u, has, *row)
		}
	})
	for i := range d.Groups {
		g := &d.Groups[i]
		g.Usage = true
		g.Summary = g.sumHead + orgGroupUsage(g.Rows, by, isShown, ok) + g.sumTail
	}
	return shown, ok
}

// orgUsageOf reads repos' usage over the last usage.CoverageDays days, by lower
// case name; ok is false when it couldn't be read.
func (s *Server) orgUsageOf(ctx context.Context, rd OrgUsageReader, repos []string) (map[string]orgRepoUsage, bool) {
	out := map[string]orgRepoUsage{}
	if len(repos) == 0 {
		return out, true
	}
	ctx, cancel := context.WithTimeout(ctx, orgUsageWithin)
	defer cancel()
	from, to := usage.CoverageRange(s.Now())
	days, err := rd.UsageDays(ctx, repos, from, to)
	if err != nil {
		s.Log.Warn("all repositories: reading usage", "repos", len(repos), "err", err)
		return nil, false
	}
	for _, d := range days {
		k := strings.ToLower(d.Repo)
		u := out[k]
		u.rows = true
		u.cover.Add(d.RunsReported, d.RunsNotKnown)
		if d.Usage != nil {
			u.usage += *d.Usage
			u.reported = true
		}
		out[k] = u
	}
	return out, true
}

// repoCoverage is repo's usage coverage over the last 7 days: the one count
// Setup, All repositories, the Report and Agents all show. ok is false
// when it can't be read (no database, or the read failed).
func (s *Server) repoCoverage(ctx context.Context, rd OrgUsageReader, repo string) (usage.Coverage, bool) {
	if rd == nil {
		return usage.Coverage{}, false
	}
	by, ok := s.orgUsageOf(ctx, rd, []string{repo})
	if !ok {
		return usage.Coverage{}, false
	}
	return by[strings.ToLower(repo)].coverage(), true
}

// coverage is the runs that reported, as every screen counts them: a run
// counts as reported only when the repository has usage numbers at all. Runs
// marked reported with no numbers behind them are not known, so Setup's
// "from N of M runs" and the home page's "usage not known" never disagree
// (#5644).
func (u orgRepoUsage) coverage() usage.Coverage {
	if u.reported {
		return u.cover
	}
	return usage.Coverage{Unknown: u.cover.Runs()}
}

// orgUsageTotal is "Usage, last 7 days" over the repositories shown.
func orgUsageTotal(shown []string, by map[string]orgRepoUsage, ok bool) *orgUsage {
	if !ok {
		return &orgUsage{Total: goingNone, Note: "Usage couldn't be read just now. Reload in a minute."}
	}
	var total float64
	reported := 0
	var cover usage.Coverage
	for _, n := range shown {
		u := by[strings.ToLower(n)]
		// Runs in a repository where none reported count as not reported.
		c := u.coverage()
		cover.Add(c.Ran, c.Unknown)
		if u.reported {
			total += u.usage
			reported++
		}
	}
	if reported == 0 {
		return &orgUsage{Total: "not known yet", Note: "No agent has reported usage yet"}
	}
	note := "From " + strconv.Itoa(reported) + " of " + plural(len(shown), "repository", "repositories")
	if cover.Unknown > 0 {
		note += " · " + cover.Text()
	}
	return &orgUsage{Total: aboutTokens(total), Note: note}
}

// orgUsageCell is a repository's "Usage per merged" cell: its usage over
// the pull requests merged in the period ("about 380k"); "not known" when
// it merged some but no run reported usage, or under 70% of the runs did
// ("not known (8 of 20 runs report)"); "about 380k · from 52 of 60 runs"
// when some runs didn't report; "—" with nothing merged or no numbers yet.
func orgUsageCell(u orgRepoUsage, has bool, row orgRow) string {
	switch {
	case !row.hasReport || row.merged == 0:
		return goingNone
	case !has || !u.reported:
		return "not known"
	case !u.cover.Enough():
		return "not known (" + u.cover.Text() + " report)"
	}
	cell := aboutTokens(u.usage / float64(row.merged))
	if u.cover.Unknown > 0 {
		cell += " · " + u.cover.From()
	}
	return cell
}

// orgGroupUsage is a group's usage in its header: " · about 9.1M tokens",
// " · usage not known" when its repositories shown have numbers but no run
// reported usage, "" when none of them is shown or has numbers.
func orgGroupUsage(rows []orgRow, by map[string]orgRepoUsage, shown map[string]bool, ok bool) string {
	if !ok {
		return ""
	}
	var total float64
	reported, known := false, false
	for _, r := range rows {
		k := strings.ToLower(r.Name)
		if !shown[k] {
			continue
		}
		u := by[k]
		known = known || u.rows || r.stats.has || r.merged > 0
		if u.reported {
			total += u.usage
			reported = true
		}
	}
	switch {
	case reported:
		return " · " + aboutTokens(total) + " tokens"
	case known:
		return " · usage not known"
	}
	return ""
}
