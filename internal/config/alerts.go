package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// Alerts says how Mergepace tells people what needs them, from a
// repository's own .mergepace.yml (docs/design/ui, "When you're away").
type Alerts struct {
	// Issue keeps one issue in the repository, "Mergepace: waiting for
	// you", up to date with what needs a person. It writes to the
	// repository, so it is off unless set.
	Issue bool `yaml:"issue"`
}

// StatusIssueLines are the lines that turn the status issue on, as the
// Setup page offers them.
const StatusIssueLines = "alerts:\n  issue: true\n"

// maxRepoFile bounds the repository file RepoAlerts reads.
const maxRepoFile = 64 << 10

// RepoAlerts reads only the alerts section of a repository's own
// .mergepace.yml (b). Other keys are left alone: they are the server's to
// read, and a file written for a newer Mergepace must not turn this off.
// A file that can't be parsed, or an alerts section with a wrong value,
// is an error, and the caller counts the status issue as off (fail
// closed).
func RepoAlerts(b []byte) (Alerts, error) {
	if len(b) > maxRepoFile {
		return Alerts{}, fmt.Errorf("%s is larger than %d KB", FileName, maxRepoFile>>10)
	}
	var f struct {
		Alerts yaml.Node `yaml:"alerts"`
	}
	if err := yaml.NewDecoder(bytes.NewReader(b)).Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return Alerts{}, fmt.Errorf("%s: %w", FileName, err)
	}
	var a Alerts
	if f.Alerts.Kind == 0 {
		return a, nil // no alerts section
	}
	if f.Alerts.Kind != yaml.MappingNode {
		return Alerts{}, fmt.Errorf("%s: line %d: alerts must be a list of settings, e.g. %q", FileName, f.Alerts.Line, "alerts: {issue: true}")
	}
	for i := 0; i+1 < len(f.Alerts.Content); i += 2 {
		if k := f.Alerts.Content[i]; k.Value != "issue" {
			return Alerts{}, fmt.Errorf("%s: line %d: %q isn't an alerts setting. Use issue.", FileName, k.Line, k.Value)
		}
	}
	if err := f.Alerts.Decode(&a); err != nil {
		return Alerts{}, fmt.Errorf("%s: %w", FileName, err)
	}
	return a, nil
}
