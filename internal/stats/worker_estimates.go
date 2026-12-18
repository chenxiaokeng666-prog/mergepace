package stats

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/usage"
)

// ---- Estimates (docs/design/usage/README.md, "4. Estimate", build step U10)

// EstimateWindow is how far back finished tasks count for the estimates.
const EstimateWindow = 90 * 24 * time.Hour

// The groups of a repository's stored estimates, from the most similar
// down (the design's groups 1 to 5). Groups 4 and 5 are stored with each
// repository too, made from the rounds of its project's or organization's
// repositories (GroupSampleStore).
const (
	EstimateBySize    = 1 // same tier, area and size
	EstimateByArea    = 2 // same tier and area
	EstimateByTier    = 3 // same tier
	EstimateByProject = 4 // same project and tier
	EstimateByOrg     = 5 // same organization and tier
)

// EstimateRow is one stored estimate (a usage_estimates row): the estimate
// of a group of the repository's finished builder tasks. A group that
// doesn't use the area or the size has them "".
type EstimateRow struct {
	Role, Tier string
	Group      int
	Area, Size string
	Estimate   usage.Estimate
}

// TaskSample is a stored task round (a usage_tasks row) the estimates are
// computed from. A Size of "" means its area and size aren't known. Repo
// is the repository it is of ("" for the one being estimated): the same
// task in two repositories is two tasks.
type TaskSample struct {
	Repo             string
	Task             string
	Round            int
	Taken            time.Time
	Tier, Area, Size string
	Usage            *float64 // nil when not known
	Merged           bool     // its pull request merged (the row has seconds to merge)
}

// TaskShown is what the first claim_granted of a task round kept: the area
// and size of the claim's paths ("" Size: not known) and the estimate shown
// when the task was handed out (nil: none was).
type TaskShown struct {
	Task       string
	Round      int
	Area, Size string
	Estimate   *usage.Estimate
	Tier       string // the task's own tier ("" when the claim didn't record one)
}

// EstimateStore is what a UsageStore may also offer: keeping the estimates
// up to date. Without it, a refresh saves the usage rows (SaveUsage) and
// leaves the estimates alone.
type EstimateStore interface {
	// SaveUsageShown is SaveUsage, with each task round's area, size and
	// shown estimate (shown, matched by task and round) written on its row
	// in the same transaction.
	SaveUsageShown(ctx context.Context, rows UsageRows, shown []TaskShown) error
	// TaskSamples reads repo's task rounds taken from since on, newest
	// first (bounded by the store).
	TaskSamples(ctx context.Context, repo string, since time.Time) ([]TaskSample, error)
	// SaveEstimates replaces all of repo's estimates with list.
	SaveEstimates(ctx context.Context, repo string, list []EstimateRow, now time.Time) error
}

// GroupSampleStore is what an EstimateStore may also offer: the rounds of
// other repositories, for the estimates of groups 4 and 5. Without it, a
// repository's estimates come from its own rounds only.
type GroupSampleStore interface {
	// GroupSamples reads the task rounds taken from since on of the
	// repositories in repo's project (none when it is in no project) and of
	// its organization, repo's own included in both, newest first (each
	// bounded by the store), each with its Repo.
	GroupSamples(ctx context.Context, repo string, since time.Time) (project, org []TaskSample, err error)
}

// ShownOn finds, for each task round, its first claim_granted among evs
// (the one at the round's Taken) and reads what it kept: the claim's paths
// and the estimate in its Detail (EstimateDetail). A round whose
// claim_granted isn't among evs gets an entry with nothing known.
func ShownOn(rounds []UsageTaskRow, evs []Event) []TaskShown {
	type key struct {
		task string
		at   int64
	}
	granted := map[key]events.Event{}
	for _, e := range evs {
		if e.Kind != events.ClaimGranted {
			continue
		}
		k := key{lowerTrim(e.Task), e.At.UnixNano()}
		if _, seen := granted[k]; !seen {
			granted[k] = e.Event
		}
	}
	out := make([]TaskShown, 0, len(rounds))
	for _, r := range rounds {
		s := TaskShown{Task: r.Task, Round: r.Round}
		if e, ok := granted[key{lowerTrim(r.Task), r.Taken.UnixNano()}]; ok {
			if paths := e.Paths.List(); len(paths) > 0 && e.Paths != events.AllPaths {
				s.Area, s.Size = usage.Area(paths), usage.TaskSize(len(paths))
			}
			est, rest, ok := CutEstimate(e.Detail)
			if ok {
				s.Estimate = &est
			}
			s.Tier, _, _ = CutTier(rest)
		}
		out = append(out, s)
	}
	return out
}

// Features that never match a real area or size: a sample whose area and
// size aren't known, and a group that doesn't look at them.
const (
	notKnown = "\x00"
	anyValue = "\x01"
)

// Estimates computes repo's stored estimates from its task rounds: a
// sample per finished task (its pull request merged), its usage the sum of
// every round's, left out when any round's usage isn't known or the task
// isn't seen whole (round 1 missing). For each tier, each area and each
// area and size, the group is kept when it has the samples usage.EstimateFor
// needs (5 or more); the rest of the ladder (other groups, the fixed
// default) is walked when a task is handed out.
func Estimates(repo string, rounds []TaskSample, now time.Time) []EstimateRow {
	byTier := samplesByTier(repo, rounds)
	var out []EstimateRow
	for _, tier := range slices.Sorted(mapKeys(byTier)) {
		list := byTier[tier]
		f := usage.Features{Repo: lowerTrim(repo), Role: usage.RoleBuilder, Tier: tier, Area: anyValue, Size: anyValue}
		if e := usage.EstimateFor(f, list, now); e.Group == EstimateByTier {
			out = append(out, EstimateRow{Role: usage.RoleBuilder, Tier: tier, Group: EstimateByTier, Estimate: e})
		}
		byArea := map[string][]usage.Sample{}
		for _, s := range list {
			if s.Size != notKnown {
				byArea[s.Area] = append(byArea[s.Area], s)
			}
		}
		for _, area := range slices.Sorted(mapKeys(byArea)) {
			in := byArea[area]
			f := usage.Features{Repo: lowerTrim(repo), Role: usage.RoleBuilder, Tier: tier, Area: area, Size: anyValue}
			if e := usage.EstimateFor(f, in, now); e.Group == EstimateByArea {
				out = append(out, EstimateRow{Role: usage.RoleBuilder, Tier: tier, Group: EstimateByArea, Area: area, Estimate: e})
			}
			sizes := map[string]bool{}
			for _, s := range in {
				sizes[s.Size] = true
			}
			for _, size := range slices.Sorted(mapKeys(sizes)) {
				f := usage.Features{Repo: lowerTrim(repo), Role: usage.RoleBuilder, Tier: tier, Area: area, Size: size}
				if e := usage.EstimateFor(f, in, now); e.Group == EstimateBySize {
					out = append(out, EstimateRow{Role: usage.RoleBuilder, Tier: tier, Group: EstimateBySize, Area: area, Size: size, Estimate: e})
				}
			}
		}
	}
	return out
}

// GroupEstimates computes repo's estimates of groups 4 and 5, for each
// tier: from the rounds of its project's repositories (project) and of its
// organization's (org), repo's own included in both, each task counted as
// Estimates counts repo's own. A tier gets a group's row only where
// usage.EstimateFor picks that group: repo has fewer than 5 samples of the
// tier itself (with 5 or more, its own group-3 row stands) and the group
// has 5 or more. Their confidence is "fair", never "good".
func GroupEstimates(repo string, project, org []TaskSample, now time.Time) []EstimateRow {
	var out []EstimateRow
	for _, g := range []struct {
		group  int
		rounds []TaskSample
	}{{EstimateByProject, project}, {EstimateByOrg, org}} {
		byTier := samplesByTier(repo, g.rounds)
		for _, tier := range slices.Sorted(mapKeys(byTier)) {
			list := byTier[tier]
			// Every sample is of the group; the repository's own are told
			// apart by their Repo, so group 3 is tried first.
			f := usage.Features{Repo: lowerTrim(repo), Role: usage.RoleBuilder, Tier: tier, Area: anyValue, Size: anyValue}
			if g.group == EstimateByProject {
				f.Project = anyValue
			} else {
				f.Organization = anyValue
			}
			for i := range list {
				list[i].Project, list[i].Organization = f.Project, f.Organization
			}
			if e := usage.EstimateFor(f, list, now); e.Group == g.group {
				out = append(out, EstimateRow{Role: usage.RoleBuilder, Tier: tier, Group: g.group, Estimate: e})
			}
		}
	}
	return out
}

// samplesByTier turns task rounds into one sample per finished task (its
// pull request merged), by tier: its usage the sum of every round's, left
// out when any round's usage isn't known or the task isn't seen whole
// (round 1 missing). A task is its repository (a round's Repo, or repo when
// it has none) and its reference, so the same reference in two
// repositories is two tasks. Each sample's Repo is its repository, lower
// case.
func samplesByTier(repo string, rounds []TaskSample) map[string][]usage.Sample {
	type key struct{ repo, task string }
	type task struct {
		repo   string
		rounds map[int]TaskSample
		merged bool
	}
	tasks := map[key]*task{}
	for _, r := range rounds {
		rp := lowerTrim(cmp.Or(strings.TrimSpace(r.Repo), repo))
		k := key{rp, lowerTrim(r.Task)}
		t := tasks[k]
		if t == nil {
			t = &task{repo: rp, rounds: map[int]TaskSample{}}
			tasks[k] = t
		}
		t.rounds[r.Round] = r
	}
	byTier := map[string][]usage.Sample{}
	for _, t := range tasks {
		first, ok := t.rounds[1]
		if !ok {
			continue
		}
		s := usage.Sample{Features: usage.Features{Repo: t.repo, Role: usage.RoleBuilder, Area: notKnown, Size: notKnown}, At: first.Taken, Known: true}
		for n := 1; n <= len(t.rounds); n++ {
			r, ok := t.rounds[n]
			if !ok || r.Usage == nil {
				s.Known = false
				break
			}
			s.Tokens += *r.Usage
			if s.Tier == "" {
				s.Tier = r.Tier
			}
			if s.Size == notKnown && r.Size != "" {
				s.Area, s.Size = r.Area, r.Size
			}
			t.merged = t.merged || r.Merged
		}
		if !s.Known || !t.merged || s.Tier == "" {
			continue
		}
		byTier[s.Tier] = append(byTier[s.Tier], s)
	}
	return byTier
}

// estimateMark starts the part of a claim_granted event's Detail that keeps
// the estimate shown when the task was handed out (EstimateDetail).
const estimateMark = "estimate "

// The confidence words in a Detail, one word each.
var confidenceWord = map[string]string{usage.ConfidenceGood: "good", usage.ConfidenceFair: "fair", usage.ConfidenceGuess: "guess"}

// EstimateDetail adds estimate e, as shown when a task was handed out, to
// a claim_granted event's Detail: "; estimate <median> <low> <high>
// <confidence> <group>" last (just "estimate …" when detail is empty), so
// actual vs estimate can be stored when the task ends (CutEstimate reads
// it back).
func EstimateDetail(detail string, e usage.Estimate) string {
	word, ok := confidenceWord[e.Confidence]
	if !ok || e.Group < 1 || e.Low < 0 || e.Median < e.Low || e.High < e.Median {
		return detail
	}
	part := fmt.Sprintf("%s%d %d %d %s %d", estimateMark, e.Median, e.Low, e.High, word, e.Group)
	if detail == "" {
		return part
	}
	return detail + "; " + part
}

// noEstimate is the estimate part of a Detail written when estimates are
// kept but none could be read: it stands where an estimate would, so text
// from a session name before it is never the last part.
const noEstimate = estimateMark + "none"

// NoEstimateDetail closes a claim_granted event's Detail with "; estimate
// none" (just "estimate none" when detail is empty): no estimate was shown.
// CutEstimate reads it as none and drops it.
func NoEstimateDetail(detail string) string {
	if detail == "" {
		return noEstimate
	}
	return detail + "; " + noEstimate
}

// CutEstimate reads the estimate EstimateDetail added to detail, and gives
// detail without it; ok is false (and rest is detail) when it has none.
// Only a well-formed last part counts, so a session name earlier in "from
// …" can't pass for one.
func CutEstimate(detail string) (e usage.Estimate, rest string, ok bool) {
	if detail == noEstimate {
		return usage.Estimate{}, "", false
	}
	if head, found := strings.CutSuffix(detail, "; "+noEstimate); found {
		return usage.Estimate{}, head, false // nothing was shown: what comes before is a name, not an estimate
	}
	var part string
	if i := strings.LastIndex(detail, "; "+estimateMark); i >= 0 {
		part, rest = detail[i+2+len(estimateMark):], detail[:i]
	} else if p, found := strings.CutPrefix(detail, estimateMark); found {
		part = p
	} else {
		return usage.Estimate{}, detail, false
	}
	f := strings.Split(part, " ")
	if len(f) != 5 {
		return usage.Estimate{}, detail, false
	}
	var n [4]int64
	for i, s := range []string{f[0], f[1], f[2], f[4]} {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 || strconv.FormatInt(v, 10) != s {
			return usage.Estimate{}, detail, false
		}
		n[i] = v
	}
	for c, word := range confidenceWord {
		if word == f[3] {
			e.Confidence = c
		}
	}
	e.Median, e.Low, e.High, e.Group = n[0], n[1], n[2], int(n[3])
	if e.Confidence == "" || e.Group < 1 || e.Group > 6 || e.Median < e.Low || e.High < e.Median {
		return usage.Estimate{}, detail, false
	}
	return e, rest, true
}

// tierMark starts the part of a claim_granted event's Detail that keeps the
// task's own tier (TierDetail).
const tierMark = "tier "

// tierWords are the tiers a Detail may record.
var tierWords = map[string]bool{"light": true, "standard": true, "strong": true}

// TierDetail adds the task's tier ("light", "standard" or "strong") to a
// claim_granted event's Detail: "; tier <tier>" (just "tier …" when detail
// is empty). Add it before the estimate (EstimateDetail), which stays last.
// Another tier word is left out. CutTier reads it back.
func TierDetail(detail, tier string) string {
	if !tierWords[tier] {
		return detail
	}
	if detail == "" {
		return tierMark + tier
	}
	return detail + "; " + tierMark + tier
}

// CutTier reads the tier TierDetail added to detail (with the estimate
// already cut off, CutEstimate), and gives detail without it; ok is false
// (and rest is detail) when it has none, as in claims written before it
// existed. Only a well-formed last part counts.
func CutTier(detail string) (tier, rest string, ok bool) {
	var part string
	if i := strings.LastIndex(detail, "; "+tierMark); i >= 0 {
		part, rest = detail[i+2+len(tierMark):], detail[:i]
	} else if p, found := strings.CutPrefix(detail, tierMark); found {
		part = p
	} else {
		return "", detail, false
	}
	if !tierWords[part] {
		return "", detail, false
	}
	return part, rest, true
}

// TaskTiersFrom is each task's own tier (by lower-case task) from the tier
// its first claim_granted among evs recorded (TierDetail). Tasks whose
// claims recorded none are left out.
func TaskTiersFrom(evs []Event) map[string]string {
	first := map[string]time.Time{}
	out := map[string]string{}
	for _, e := range evs {
		if e.Kind != events.ClaimGranted || e.Task == "" {
			continue
		}
		_, rest, _ := CutEstimate(e.Detail)
		tier, _, ok := CutTier(rest)
		if !ok {
			continue
		}
		k := lowerTrim(e.Task)
		if at, seen := first[k]; seen && !e.At.Before(at) {
			continue
		}
		first[k], out[k] = e.At, tier
	}
	return out
}
