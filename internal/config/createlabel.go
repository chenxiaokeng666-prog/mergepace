package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// CreateLabelLines are the lines that let Mergepace create the task label,
// as the first run offers them (docs/design/ui, "Setup in the fewest
// steps", section 1, step 2): one commit switches the write on, and
// Mergepace writes nothing before it lands.
const CreateLabelLines = "tasks:\n  create_label: true\n"

// RepoCreateLabel reads only tasks.create_label from a repository's own
// .mergepace.yml (b). Other keys are left alone, as RepoAlerts does. A file
// that can't be parsed, or a value that isn't true or false, is an error,
// and the caller counts it as off (fail closed).
func RepoCreateLabel(b []byte) (bool, error) {
	if len(b) > maxRepoFile {
		return false, fmt.Errorf("%s is larger than %d KB", FileName, maxRepoFile>>10)
	}
	var f struct {
		Tasks yaml.Node `yaml:"tasks"`
	}
	if err := yaml.NewDecoder(bytes.NewReader(b)).Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("%s: %w", FileName, err)
	}
	if f.Tasks.Kind == 0 {
		return false, nil // no tasks section
	}
	if f.Tasks.Kind != yaml.MappingNode {
		return false, fmt.Errorf("%s: line %d: tasks must be a list of settings, e.g. %q", FileName, f.Tasks.Line, "tasks: {create_label: true}")
	}
	for i := 0; i+1 < len(f.Tasks.Content); i += 2 {
		if f.Tasks.Content[i].Value != "create_label" {
			continue
		}
		var on bool
		if err := f.Tasks.Content[i+1].Decode(&on); err != nil {
			return false, fmt.Errorf("%s: line %d: tasks.create_label must be true or false", FileName, f.Tasks.Content[i+1].Line)
		}
		return on, nil
	}
	return false, nil
}

// How CreateLabelChange says to change an existing .mergepace.yml.
const (
	// LabelAddLines: add the lines at the end of the file (no tasks
	// section yet).
	LabelAddLines = "add"
	// LabelAddUnder: add the line under the file's tasks: section.
	LabelAddUnder = "under"
	// LabelSetTrue: the file already has tasks.create_label; change its
	// value to true.
	LabelSetTrue = "set"
)

// CreateLabelChange says how to turn tasks.create_label on in an existing
// .mergepace.yml (b) without breaking it: adding a second tasks: section
// would make the whole file unreadable (a key defined twice). how is
// LabelAddLines, LabelAddUnder or LabelSetTrue, and lines is the text to
// add (or the line to end up with), indented as the file's tasks section
// is. A file that can't be parsed is an error: nothing can be added to it
// safely, so the person fixes it first.
func CreateLabelChange(b []byte) (how, lines string, err error) {
	if len(b) > maxRepoFile {
		return "", "", fmt.Errorf("%s is larger than %d KB", FileName, maxRepoFile>>10)
	}
	var doc yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(b)).Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return "", "", fmt.Errorf("%s: %w", FileName, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return LabelAddLines, CreateLabelLines, nil // empty file
	}
	// A node tree doesn't catch a key defined twice; decoding it does.
	var keys map[string]yaml.Node
	if err := doc.Decode(&keys); err != nil {
		return "", "", fmt.Errorf("%s: %w", FileName, err)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return "", "", fmt.Errorf("%s: line %d: the file must be a list of settings", FileName, root.Line)
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "tasks" {
			continue
		}
		tasks := root.Content[i+1]
		if tasks.Kind == yaml.ScalarNode && tasks.Tag == "!!null" {
			return LabelAddUnder, "  create_label: true\n", nil // "tasks:" with nothing under it
		}
		if tasks.Kind != yaml.MappingNode {
			return "", "", fmt.Errorf("%s: line %d: tasks must be a list of settings, e.g. %q", FileName, tasks.Line, "tasks: {create_label: true}")
		}
		for j := 0; j+1 < len(tasks.Content); j += 2 {
			if tasks.Content[j].Value == "create_label" {
				return LabelSetTrue, "create_label: true", nil
			}
		}
		if tasks.Style&yaml.FlowStyle != 0 || len(tasks.Content) == 0 {
			return LabelAddUnder, "create_label: true", nil
		}
		indent := tasks.Content[0].Column - 1
		if indent < 1 {
			indent = 2
		}
		return LabelAddUnder, strings.Repeat(" ", indent) + "create_label: true\n", nil
	}
	return LabelAddLines, CreateLabelLines, nil
}
