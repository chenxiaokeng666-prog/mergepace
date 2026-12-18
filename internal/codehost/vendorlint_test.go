package codehost

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// vendorName is the fixed list of vendor names the core must not use
// (docs/design/hosts, "Rules for builders and reviewers"). Extend it with
// each adapter.
var vendorName = regexp.MustCompile(`(?i)(github|gitlab|bitbucket|gitea|forgejo|azure ?devops|jira)`)

// modulePath is this repository's module path, left out before matching.
const modulePath = "github.com/mergepace/mergepace"

// adapterDir says whether a package directory is an adapter's, where
// vendor names belong: internal/codehost/<kind> (and its kit),
// internal/route/sources/<kind> and internal/agentrules/sources/<kind>.
func adapterDir(dir string) bool {
	for _, p := range []string{"internal/codehost/", "internal/route/sources/", "internal/agentrules/sources/"} {
		if strings.HasPrefix(dir, p) && len(dir) > len(p) {
			return true
		}
	}
	return false
}

// today are the packages that name a vendor now. It may only shrink: a
// package that stops naming one must leave this list (the test says so),
// and a new package can't join it. Each moves into an adapter in the
// build steps that follow (docs/design/hosts, "Build order").
var today = []string{
	"cmd/mergepace", "internal/agenttoken", "internal/auth",
	"internal/codehost", // doc comments that name the first adapter
	"internal/config", "internal/events", "internal/ghapp", "internal/github",
	"internal/integration", "internal/launcher", "internal/launcher/actions",
	"internal/launcher/startevent", "internal/launcher/webhook", "internal/lease", "internal/levels",
	"internal/match", "internal/mergerule",
	"internal/oauth", "internal/prompts", "internal/route", "internal/settings",
	"internal/setupcheck", "internal/sim", "internal/store",
	"internal/testbudget", "internal/testdb", "internal/web",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's directory")
		}
		dir = parent
	}
}

// naming lists the packages (directories, slash-separated from the root)
// whose Go files name a vendor.
func naming(t *testing.T, root string) []string {
	t.Helper()
	found := map[string]bool{}
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			rel, _ := filepath.Rel(root, filepath.Dir(path))
			rel = filepath.ToSlash(rel)
			if adapterDir(rel+"/") || found[rel] {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			// The module's own path is in every import of this
			// repository's packages: it names where the code lives, not a
			// code host the code uses.
			if vendorName.Match(bytes.ReplaceAll(b, []byte(modulePath), nil)) {
				found[rel] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var out []string
	for k := range found {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestNoVendorNameOutsideAdapters(t *testing.T) {
	t.Parallel()
	for _, p := range naming(t, repoRoot(t)) {
		if !slices.Contains(today, p) {
			t.Errorf("%s names a code host or tracker (GitHub, GitLab, Jira…). Only an adapter may: move it under internal/codehost/<kind>, internal/route/sources/<kind> or internal/agentrules/sources/<kind>, or take the name from the adapter's Info or Spec.", p)
		}
	}
}

func TestVendorAllowlistOnlyShrinks(t *testing.T) {
	t.Parallel()
	named := naming(t, repoRoot(t))
	for _, p := range today {
		if !slices.Contains(named, p) {
			t.Errorf("%s no longer names a vendor: remove it from the list in vendorlint_test.go so it can't start again.", p)
		}
	}
}

func TestAdapterDir(t *testing.T) {
	t.Parallel()
	for dir, want := range map[string]bool{
		"internal/codehost/githubhost/": true, "internal/codehost/codehosttest/": true,
		"internal/route/sources/jira/": true, "internal/codehost/": false, "internal/web/": false,
		"internal/route/": false, "internal/agentrules/sources/jira/": true,
		"internal/agentrules/sources/": false,
	} {
		if adapterDir(dir) != want {
			t.Errorf("adapterDir(%q) = %v, want %v", dir, !want, want)
		}
	}
}
