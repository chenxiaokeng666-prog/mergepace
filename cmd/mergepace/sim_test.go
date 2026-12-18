package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/sim"
)

func TestSimText(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := simMain(context.Background(), []string{"--agents", "2", "--hours", "2"}, &out, &errOut); err != nil {
		t.Fatalf("sim: %v\n%s", err, errOut.String())
	}
	for _, want := range []string{"Simulated 2.0 h with 2 agents on 1 repository", "Merges:", "Time to merge", "Waits by cause:",
		"Code host calls by Mergepace, per installation:", "org1:", "Server: CPU", "Database queries:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
}

// The code host limit options reach the simulator, and its report says how
// many runs the limit stopped (#1419).
func TestSimHostLimitFlags(t *testing.T) {
	var out, errOut bytes.Buffer
	args := []string{"--agents", "3", "--hours", "2", "--agent-fail", "0", "--min-agents", "3", "--host-limit-rate", "0.9", "--host-limit-reset", "1h", "--json"}
	if err := simMain(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("sim: %v\n%s", err, errOut.String())
	}
	var rep struct {
		HostLimited int            `json:"host_limited_runs"`
		HeldCodes   map[string]int `json:"held_codes"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	// A launcher waits an hour after a limited run: over 2 hours, each of
	// the 3 launchers runs at most 3 times.
	if rep.HostLimited == 0 || rep.HostLimited > 9 || rep.HeldCodes["code_host_limit"] == 0 {
		t.Errorf("report: %+v\n%s", rep, out.String())
	}
}

// #1572 item 5: --workers and --host-limit-account reach the simulator.
func TestSimWorkerFlags(t *testing.T) {
	var got sim.Config
	old := simRun
	simRun = func(_ context.Context, cfg sim.Config) (*sim.Report, error) { got = cfg; return &sim.Report{}, nil }
	t.Cleanup(func() { simRun = old })
	var out, errOut bytes.Buffer
	if err := simMain(context.Background(), []string{"--workers", "2", "--host-limit-account", "--json"}, &out, &errOut); err != nil {
		t.Fatalf("sim: %v\n%s", err, errOut.String())
	}
	if got.Workers != 2 || !got.HostLimitAccount {
		t.Errorf("config: workers %d, account %v", got.Workers, got.HostLimitAccount)
	}
	if err := simMain(context.Background(), nil, &out, &errOut); err != nil || got.Workers != 0 || got.HostLimitAccount {
		t.Errorf("defaults: %v, workers %d, account %v", err, got.Workers, got.HostLimitAccount)
	}
}

func TestSimJSON(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := simMain(context.Background(), []string{"--agents", "2", "--hours", "1", "--json"}, &out, &errOut); err != nil {
		t.Fatalf("sim: %v\n%s", err, errOut.String())
	}
	var rep struct {
		Agents        int `json:"agents"`
		Installations []struct {
			Owner string `json:"owner"`
		} `json:"installations"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if rep.Agents != 2 || len(rep.Installations) != 1 || rep.Installations[0].Owner != "org1" {
		t.Errorf("report: %+v", rep)
	}
	if errOut.Len() != 0 {
		t.Errorf("--json printed to stderr: %q", errOut.String())
	}
}

func TestSimBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--agents", "0"},
		{"--hours", "0"},
		{"--repos", "2", "--orgs", "3"},
		{"--flaky", "1.5"},
		{"--host-limit-rate", "1"},
		{"--host-limit-reset", "0s"},
		{"--min-agents", "0"},
		{"--workers", "101"},
		{"--host-limit-account"},
		{"--nope"},
		{"extra"},
	} {
		var out, errOut bytes.Buffer
		err := simMain(context.Background(), args, &out, &errOut)
		if err == nil {
			t.Errorf("%v: no error", args)
			continue
		}
		if out.Len() != 0 {
			t.Errorf("%v: printed a report: %s", args, out.String())
		}
	}
}

func TestSimStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	err := simMain(ctx, []string{"--agents", "1", "--hours", "1"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("a stopped run: %v", err)
	}
}

// #1618: --org-agents and --org-calls reach the simulator; a plain run
// leaves both off.
func TestSimOrgFlags(t *testing.T) {
	var got sim.Config
	old := simRun
	simRun = func(_ context.Context, cfg sim.Config) (*sim.Report, error) {
		got = cfg
		return &sim.Report{}, nil
	}
	t.Cleanup(func() { simRun = old })
	var out, errOut bytes.Buffer
	if err := simMain(context.Background(), []string{"--org-agents", "40, 5", "--org-calls", "10"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if len(got.OrgAgents) != 2 || got.OrgAgents[0] != 40 || got.OrgAgents[1] != 5 || got.OrgCalls != 10 {
		t.Errorf("settings: %+v", got)
	}
	if err := simMain(context.Background(), nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if got.OrgAgents != nil || got.OrgCalls != 0 {
		t.Errorf("a plain run: %+v", got)
	}
	for _, args := range [][]string{{"--org-agents", "x"}, {"--org-agents", "5,0"}, {"--org-calls", "-1"}, {"--org-calls", "10"}} {
		if err := simMain(context.Background(), args, &out, &errOut); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}
