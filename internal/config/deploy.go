package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Deploy says how Mergepace tells that a repository's default branch is
// deployed (docs/design/launch, "A ready-made team", part 3, "Deploy
// fact"). Nothing to set when the code host already reports deployments:
// Mergepace reads those. Like Alerts it is accepted in the server's file,
// but only a repository's own .mergepace.yml on its default branch counts
// (RepoDeploy).
type Deploy struct {
	// Workflow is the file name of the CI workflow that deploys the
	// default branch (e.g. deploy.yml), for deploys the code host doesn't
	// report as deployments. Empty: the code host's deployments.
	Workflow string `yaml:"workflow"`
}

// workflowFile is a plain workflow file name, as deploy.workflow takes it.
var workflowFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}\.ya?ml$`)

// validate checks deploy.workflow: empty, or a plain workflow file
// name (no folder).
func (d Deploy) validate() error {
	if d.Workflow != "" && !workflowFile.MatchString(d.Workflow) {
		return fmt.Errorf("deploy.workflow must be the file name of a workflow, e.g. deploy.yml (no folder), not %q", d.Workflow)
	}
	return nil
}

// RepoDeploy reads only the deploy section of a repository's own
// .mergepace.yml (b); other keys are left alone, as RepoAlerts does. A file
// that can't be parsed, or a deploy section with an unknown key or a value
// that isn't a workflow file name, is an error: the caller then reads the
// code host's deployments, as when nothing is set.
func RepoDeploy(b []byte) (Deploy, error) {
	if len(b) > maxRepoFile {
		return Deploy{}, fmt.Errorf("%s is larger than %d KB", FileName, maxRepoFile>>10)
	}
	var f struct {
		Deploy yaml.Node `yaml:"deploy"`
	}
	if err := yaml.NewDecoder(bytes.NewReader(b)).Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return Deploy{}, fmt.Errorf("%s: %w", FileName, err)
	}
	var d Deploy
	if f.Deploy.Kind == 0 {
		return d, nil // no deploy section
	}
	if f.Deploy.Kind != yaml.MappingNode {
		return Deploy{}, fmt.Errorf("%s: line %d: deploy must be a list of settings, e.g. %q", FileName, f.Deploy.Line, "deploy: {workflow: deploy.yml}")
	}
	for i := 0; i+1 < len(f.Deploy.Content); i += 2 {
		k, v := f.Deploy.Content[i], f.Deploy.Content[i+1]
		if k.Value != "workflow" {
			return Deploy{}, fmt.Errorf("%s: line %d: %q isn't a deploy setting. Use workflow.", FileName, k.Line, k.Value)
		}
		if v.Kind != yaml.ScalarNode || (v.Tag != "!!str" && v.Tag != "!!null") {
			return Deploy{}, fmt.Errorf("%s: line %d: deploy.workflow must be a workflow file name, e.g. deploy.yml", FileName, v.Line)
		}
		if v.Tag == "!!str" {
			d.Workflow = strings.TrimSpace(v.Value)
		}
	}
	if err := d.validate(); err != nil {
		return Deploy{}, fmt.Errorf("%s: %w", FileName, err)
	}
	return d, nil
}
