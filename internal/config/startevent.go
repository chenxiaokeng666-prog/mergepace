package config

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// RepoStartEvent reads only launch.start_event from a repository's own
// .mergepace.yml (b); other keys are left alone, as RepoCreateLabel does.
// A file that can't be parsed, is larger than a .mergepace.yml may be, or
// has a value that isn't true counts as off (fail closed): the step then
// offers the line again.
func RepoStartEvent(b []byte) bool {
	if len(b) > maxRepoFile {
		return false
	}
	var f struct {
		Launch struct {
			StartEvent yaml.Node `yaml:"start_event"`
		} `yaml:"launch"`
	}
	if err := yaml.NewDecoder(bytes.NewReader(b)).Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	n := f.Launch.StartEvent
	return n.Kind == yaml.ScalarNode && n.Tag == "!!bool" && strings.EqualFold(n.Value, "true")
}
