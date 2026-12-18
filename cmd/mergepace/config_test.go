package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope.yml")
	present := filepath.Join(dir, "here.yml")
	if err := os.WriteFile(present, []byte("tasks:\n  label: todo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func(def string, args ...string) (config.Config, bool, error) {
		flags := flag.NewFlagSet("test", flag.ContinueOnError)
		path := flags.String("config", def, "settings file")
		if err := flags.Parse(args); err != nil {
			t.Fatal(err)
		}
		return loadConfig(flags, *path)
	}

	// The default file may be missing: the defaults are used.
	c, found, err := load(missing)
	if err != nil || found || c.Tasks.Label != config.Default().Tasks.Label {
		t.Fatalf("default file missing: found %v, err %v", found, err)
	}
	// A file named with --config must exist.
	var me *config.MissingError
	if _, found, err := load(config.FileName, "--config", missing); found || !errors.As(err, &me) || me.Path != missing {
		t.Fatalf("--config missing: found %v, err %v", found, err)
	}
	// Even when it's the default name.
	if _, _, err := load(missing, "--config", missing); !errors.As(err, &me) {
		t.Fatalf("--config naming the default, missing: %v", err)
	}
	c, found, err = load(config.FileName, "--config", present)
	if err != nil || !found || c.Tasks.Label != "todo" {
		t.Fatalf("--config present: found %v, err %v, label %q", found, err, c.Tasks.Label)
	}
}

// TestMissingConfigExits runs the command itself: replay and serve stop
// with exit 2 and a plain message when --config names a missing file.
func TestMissingConfigExits(t *testing.T) {
	if args := os.Getenv("MERGEPACE_TEST_MAIN"); args != "" {
		os.Args = append([]string{"mergepace"}, strings.Split(args, "\x1f")...)
		main()
		os.Exit(0)
	}
	missing := filepath.Join(t.TempDir(), "nope.yml")
	for _, args := range [][]string{
		{"replay", "--repo", "acme/app", "--config", missing},
		{"serve", "--config", missing},
	} {
		// A regression would start serving: the timeout stops it.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMissingConfigExits$")
		cmd.Env = append(os.Environ(), "MERGEPACE_TEST_MAIN="+strings.Join(args, "\x1f"),
			"ADDR=", "PORT=", "MERGEPACE_UI_TOKEN=", "MERGEPACE_APP_CLIENT_ID=", "MERGEPACE_APP_ID=")
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Fatalf("%s: err %v, want exit 2 (stderr %q)", args[0], err, stderr.String())
		}
		want := "mergepace: " + missing + " doesn't exist. Check the path, or leave out --config to use .mergepace.yml if present."
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("%s: stderr %q, want %q", args[0], stderr.String(), want)
		}
	}
}
