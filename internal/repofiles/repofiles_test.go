package repofiles

import (
	"reflect"
	"testing"
)

func folder(p string, files ...string) Folder { return Folder{Path: p, Files: files, Readable: true} }

func status(t *testing.T, rs []Result, kind string) Result {
	t.Helper()
	for _, r := range rs {
		if r.Kind == kind {
			return r
		}
	}
	t.Fatalf("no result for %q", kind)
	return Result{}
}

func TestRegistryOrderAndNames(t *testing.T) {
	t.Parallel()
	want := []string{"agents", "contributing", "pr_template", "issue_templates", "security", "codeowners", "gitignore_secrets", "readme", "license", "editorconfig", "ci_tests"}
	var got []string
	for _, r := range Check(Facts{}) {
		got = append(got, r.Kind)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
}

func TestEmptyFactsCantCheck(t *testing.T) {
	t.Parallel()
	for _, r := range Check(Facts{}) {
		if r.Status != CantCheck {
			t.Errorf("%s with no facts = %v, want can't check", r.Kind, r.Status)
		}
	}
}

func TestFileKinds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		kind    string
		folders []Folder
		want    Status
		paths   []string
	}{
		{"contributing root", "contributing", []Folder{folder("", "CONTRIBUTING.md")}, Present, []string{"CONTRIBUTING.md"}},
		{"contributing in docs, any case", "contributing", []Folder{folder(""), folder("docs", "contributing.md")}, Present, []string{"docs/contributing.md"}},
		{"contributing missing", "contributing", []Folder{folder("", "README.md"), folder("docs")}, Missing, nil},
		{"contributing unreadable", "contributing", []Folder{folder("", "README.md"), {Path: ".host"}}, CantCheck, nil},
		{"found beats unreadable", "contributing", []Folder{folder("", "CONTRIBUTING.md"), {Path: ".host"}}, Present, []string{"CONTRIBUTING.md"}},
		{"pr template in host folder", "pr_template", []Folder{folder(""), folder(".host", "PULL_REQUEST_TEMPLATE.md")}, Present, []string{".host/PULL_REQUEST_TEMPLATE.md"}},
		{"pr template folder", "pr_template", []Folder{folder(".host", "PULL_REQUEST_TEMPLATE/")}, Present, []string{".host/PULL_REQUEST_TEMPLATE/"}},
		{"pr template missing", "pr_template", []Folder{folder(".host", "x.md")}, Missing, nil},
		{"issue templates", "issue_templates", []Folder{folder(".host", "ISSUE_TEMPLATE/")}, Present, []string{".host/ISSUE_TEMPLATE/"}},
		{"issue templates missing", "issue_templates", []Folder{folder(".host")}, Missing, nil},
		{"security", "security", []Folder{folder("", "SECURITY.md")}, Present, []string{"SECURITY.md"}},
		{"security unreadable", "security", []Folder{{Path: ""}}, CantCheck, nil},
		{"codeowners in host folder", "codeowners", []Folder{folder(".host", "CODEOWNERS")}, Present, []string{".host/CODEOWNERS"}},
		{"codeowners missing", "codeowners", []Folder{folder("")}, Missing, nil},
		{"readme any extension", "readme", []Folder{folder("", "README.rst")}, Present, []string{"README.rst"}},
		{"readme missing", "readme", []Folder{folder("", "main.go")}, Missing, nil},
		{"license", "license", []Folder{folder("", "LICENSE")}, Present, []string{"LICENSE"}},
		{"license spelled licence", "license", []Folder{folder("", "LICENCE.txt")}, Present, []string{"LICENCE.txt"}},
		{"license missing", "license", []Folder{folder("")}, Missing, nil},
		{"editorconfig root", "editorconfig", []Folder{folder("", ".editorconfig")}, Present, []string{".editorconfig"}},
		{"editorconfig only counts at root", "editorconfig", []Folder{folder(""), folder("docs", ".editorconfig")}, Missing, nil},
		{"editorconfig: unreadable docs doesn't matter", "editorconfig", []Folder{folder(""), {Path: "docs"}}, Missing, nil},
		{"editorconfig: unreadable root", "editorconfig", []Folder{{Path: ""}}, CantCheck, nil},
		{"no folders given", "readme", nil, CantCheck, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := status(t, Check(Facts{Folders: c.folders}), c.kind)
			if r.Status != c.want {
				t.Fatalf("status = %v, want %v", r.Status, c.want)
			}
			if !reflect.DeepEqual(r.Paths, c.paths) {
				t.Fatalf("paths = %v, want %v", r.Paths, c.paths)
			}
			if c.want == CantCheck && r.Why == "" {
				t.Fatal("can't check says nothing about why")
			}
		})
	}
}

func TestAgents(t *testing.T) {
	t.Parallel()
	vendor := []string{"VENDOR.md", ".host/vendor-instructions.md", ".tool/rules/"}
	cases := []struct {
		name    string
		folders []Folder
		want    Status
		vendor  []string
	}{
		{"AGENTS.md", []Folder{folder("", "AGENTS.md", "VENDOR.md")}, Present, nil},
		{"AGENTS.md in docs", []Folder{folder(""), folder("docs", "AGENTS.md")}, Present, nil},
		{"only vendor files", []Folder{folder("", "vendor.md"), folder(".host", "vendor-instructions.md")}, Missing, []string{"VENDOR.md", ".host/vendor-instructions.md"}},
		{"vendor folder", []Folder{folder(""), folder(".tool", "rules/")}, Missing, []string{".tool/rules/"}},
		{"nothing", []Folder{folder(""), folder(".host")}, Missing, nil},
		{"unreadable", []Folder{folder("", "VENDOR.md"), {Path: ".host"}}, CantCheck, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := status(t, Check(Facts{Folders: c.folders, VendorFiles: vendor}), "agents")
			if r.Status != c.want {
				t.Fatalf("status = %v, want %v", r.Status, c.want)
			}
			if !reflect.DeepEqual(r.VendorFiles, c.vendor) {
				t.Fatalf("vendor = %v, want %v", r.VendorFiles, c.vendor)
			}
		})
	}
}

func TestGitignoreSecrets(t *testing.T) {
	t.Parallel()
	g := func(lines ...string) Text { return Text{Exists: true, Readable: true, Lines: lines} }
	cases := []struct {
		name string
		in   Text
		want Status
	}{
		{"unreadable", Text{}, CantCheck},
		{"no file", Text{Readable: true}, Missing},
		{"both covered", g("bin/", ".env*", "*.pem"), Present},
		{"env spelled out, key files", g(".env", ".env.*", "id_rsa"), Present},
		{"anchored", g("/.env*", "/*.key"), Present},
		{"env only", g(".env*"), Missing},
		{"keys only", g("*.pem"), Missing},
		{"only .env, not .env.*", g(".env", "*.pem"), Missing},
		{"comment doesn't count", g("# .env*", "# *.pem"), Missing},
		{"negated again", g(".env*", "*.pem", "!.env*"), Missing},
		{"empty file", g(), Missing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := status(t, Check(Facts{Gitignore: c.in}), "gitignore_secrets")
			if r.Status != c.want {
				t.Fatalf("status = %v (%s), want %v", r.Status, r.Why, c.want)
			}
			if c.want == Missing && r.Why == "" {
				t.Fatal("missing says nothing about what lines are lacking")
			}
		})
	}
}

func TestCI(t *testing.T) {
	t.Parallel()
	for in, want := range map[Tri]Status{Yes: Present, No: Missing, Unknown: CantCheck} {
		if got := status(t, Check(Facts{CIRan: in}), "ci_tests").Status; got != want {
			t.Errorf("CIRan %v = %v, want %v", in, got, want)
		}
	}
}

func TestNewKindIsOneEntry(t *testing.T) {
	t.Parallel()
	r := Default()
	if err := r.Register(Kind{Name: "made_up", File: "MADE_UP.md", Names: []string{"MADE_UP.md"}}); err != nil {
		t.Fatal(err)
	}
	rs := r.Check(Facts{Folders: []Folder{folder("", "MADE_UP.md")}})
	if len(rs) != 12 || rs[11].Kind != "made_up" || rs[11].Status != Present {
		t.Fatalf("made-up kind result = %+v", rs)
	}
	if len(Default().Kinds()) != 11 {
		t.Fatal("registering on one registry changed another")
	}
}

func TestRegisterRefuses(t *testing.T) {
	t.Parallel()
	r := Default()
	if r.Register(Kind{}) == nil {
		t.Error("empty name accepted")
	}
	if r.Register(Kind{Name: "readme"}) == nil {
		t.Error("repeated name accepted")
	}
}
