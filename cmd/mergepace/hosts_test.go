package main

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

func TestServerHost(t *testing.T) {
	t.Parallel()
	list := func(es ...config.HostEntry) config.Config { return config.Config{HostList: es} }
	cases := []struct {
		name    string
		cfg     config.Config
		ghHost  string
		want    string
		wantErr []string
	}{
		{name: "no hosts: github.com", ghHost: "github.com", want: "github.com"},
		{name: "no hosts: enterprise server", ghHost: "ghe.example.com", want: "ghe.example.com"},
		{name: "no code host", cfg: list(config.HostEntry{Kind: "github"}), ghHost: "", want: ""},
		{name: "listed github.com", cfg: list(config.HostEntry{Kind: "github"}), ghHost: "github.com", want: "github.com"},
		{name: "listed enterprise", cfg: list(config.HostEntry{Kind: "github"}, config.HostEntry{Kind: "github", URL: "https://GHE.example.com"}), ghHost: "ghe.example.com", want: "ghe.example.com"},
		{name: "not listed", cfg: list(config.HostEntry{Kind: "github"}), ghHost: "ghe.example.com",
			wantErr: []string{"GITHUB_API_URL points at ghe.example.com", "doesn't list it", `"- kind: github"`, "url: https://ghe.example.com"}},
		{name: "other kind", cfg: list(config.HostEntry{Kind: "gitlab", URL: "https://ghe.example.com", AppID: "a", SecretEnv: "S"}), ghHost: "ghe.example.com",
			wantErr: []string{"ghe.example.com", `lists it as kind "gitlab"`}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := serverHost(c.cfg, c.ghHost)
			if len(c.wantErr) > 0 {
				if err == nil {
					t.Fatalf("want an error, got host %q", got)
				}
				for _, w := range c.wantErr {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q lacks %q", err, w)
					}
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestHostsSummaryHasNoSecrets(t *testing.T) {
	t.Parallel()
	cfg := config.Config{HostList: []config.HostEntry{
		{Kind: "github"},
		{Kind: "gitlab", URL: "https://gitlab.example.com", AppID: "app-1234", SecretEnv: "GL_SECRET_NAME"},
	}}
	got := hostsSummary(cfg)
	if got != "github github.com, gitlab gitlab.example.com" {
		t.Fatalf("got %q", got)
	}
}
