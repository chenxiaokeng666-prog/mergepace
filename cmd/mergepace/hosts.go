package main

import (
	"fmt"
	"strings"

	"github.com/mergepace/mergepace/internal/config"
)

// serverHost works out which listed host the server's code host is, and
// returns its config ID: the host name every stored row is keyed by.
//
// Not listing hosts keeps today's behaviour: the one host is the one the
// code host connection points at (github.com when GITHUB_API_URL isn't
// set). With hosts: set, that host must be listed, as a github host
// (fail closed). No code host connection (ghHost "") gives "" and no error.
func serverHost(cfg config.Config, ghHost string) (string, error) {
	if ghHost == "" {
		return "", nil
	}
	if len(cfg.HostList) == 0 {
		return ghHost, nil
	}
	h, ok := cfg.HostByID(ghHost)
	if ok && h.Kind == "github" {
		return h.ID, nil
	}
	reason := "doesn't list it"
	if ok {
		reason = fmt.Sprintf("lists it as kind %q, not \"github\"", h.Kind)
	}
	return "", fmt.Errorf("GITHUB_API_URL points at %s, but hosts: in .mergepace.yml %s. Add \"- kind: github\" with \"url: https://%s\", or point GITHUB_API_URL at a listed host",
		ghHost, reason, ghHost)
}

// hostsSummary lists the listed hosts for the start log: kind and host name
// only, never an app ID or a secret name.
func hostsSummary(cfg config.Config) string {
	hs := cfg.Hosts()
	parts := make([]string, len(hs))
	for i, h := range hs {
		parts[i] = h.Kind + " " + h.ID
	}
	return strings.Join(parts, ", ")
}
