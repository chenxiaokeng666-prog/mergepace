package web

import (
	"slices"

	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stuck"
)

// fillWaitsFor sets PR.WaitsFor on prs: the older open pull requests
// (lower number) in flight that change a file this one changes, so stacked
// pull requests can show once (stuck.groupChains). Built from the router's
// view of the open pull requests only: nothing is read from the code host.
func fillWaitsFor(prs []stuck.PR, inFlight []route.InFlight) {
	files := map[int]map[string]bool{}
	for _, fl := range inFlight {
		if fl.PR <= 0 || len(fl.Paths) == 0 {
			continue
		}
		set := files[fl.PR]
		if set == nil {
			set = map[string]bool{}
			files[fl.PR] = set
		}
		for _, p := range fl.Paths {
			set[p] = true
		}
	}
	for i := range prs {
		mine := files[prs[i].Number]
		var waits []int
		for n, theirs := range files {
			if n >= prs[i].Number {
				continue
			}
			for p := range mine {
				if theirs[p] {
					waits = append(waits, n)
					break
				}
			}
		}
		slices.Sort(waits)
		prs[i].WaitsFor = waits
	}
}
