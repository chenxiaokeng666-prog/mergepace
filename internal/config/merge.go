package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// Setting is one switch to turn on in a .mergepace.yml: Path is its keys
// from the top (for example launch, start_event).
type Setting struct{ Path []string }

// The switches the first run, Setup and Agents › CI turn on, as Settings.
var (
	CreateLabelSetting = Setting{Path: []string{"tasks", "create_label"}}
	StatusIssueSetting = Setting{Path: []string{"alerts", "issue"}}
	StartEventSetting  = Setting{Path: []string{"launch", "start_event"}}
)

// Dotted is the setting as people read it: launch.start_event.
func (s Setting) Dotted() string { return strings.Join(s.Path, ".") }

// AlreadySet is a setting the file already has with another value, which
// MergeSettings never changes.
type AlreadySet struct {
	Setting Setting
	// Now is the value as written in the file.
	Now string
}

// MergeSettings turns each setting on (true) in a repository's own
// .mergepace.yml, old (found false: there is none yet). It adds only what
// is missing and keeps everything else as it is: comments, order and every
// value. A setting that is already true is left alone; one set to anything
// else is never changed and comes back in already. Nothing to add gives old
// back byte for byte. A file that can't be parsed, defines a key twice, is
// not a list of settings, is larger than a .mergepace.yml may be, or has a
// section in a form that can't hold the setting is an error whose text says
// why: nothing is guessed, and the caller falls back to the lines to add
// by hand.
func MergeSettings(old []byte, found bool, settings ...Setting) (out []byte, already []AlreadySet, err error) {
	if len(old) > maxRepoFile {
		return nil, nil, fmt.Errorf("%s is larger than %d KB", FileName, maxRepoFile>>10)
	}
	var doc yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(old)).Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("%s: %w", FileName, err)
	}
	if !found || doc.Kind == 0 || len(doc.Content) == 0 || isNull(doc.Content[0]) && !hasComments(&doc) {
		// No file, or nothing in it: just the lines.
		fresh := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, s := range settings {
			set(fresh, s.Path)
		}
		b, err := encode(fresh)
		return b, nil, err
	}
	// A node tree doesn't catch a key defined twice; decoding does.
	var keys map[string]yaml.Node
	if err := doc.Decode(&keys); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", FileName, err)
	}
	root := doc.Content[0]
	if isNull(root) {
		// Only comments: the settings go after them.
		root.Kind, root.Tag, root.Value = yaml.MappingNode, "!!map", ""
	}
	if root.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("%s: line %d: the file must be a list of settings", FileName, root.Line)
	}
	changed := false
	for _, s := range settings {
		now, state, err := lookup(root, s.Path)
		if err != nil {
			return nil, nil, err
		}
		switch state {
		case settingOn:
		case settingOther:
			already = append(already, AlreadySet{Setting: s, Now: now})
		default:
			if err := set(root, s.Path); err != nil {
				return nil, nil, err
			}
			changed = true
		}
	}
	if !changed {
		return old, already, nil
	}
	out, err = encode(&doc)
	return out, already, err
}

const (
	settingMissing = iota
	settingOn
	settingOther
)

func isNull(n *yaml.Node) bool { return n.Kind == yaml.ScalarNode && n.Tag == "!!null" }

func hasComments(doc *yaml.Node) bool {
	return doc.HeadComment != "" || doc.FootComment != "" || len(doc.Content) > 0 && (doc.Content[0].HeadComment != "" || doc.Content[0].FootComment != "")
}

// lookup finds path under m: settingMissing, settingOn (true), or
// settingOther with the value as written. A section that is not a list of
// settings is an error.
func lookup(m *yaml.Node, path []string) (now string, state int, err error) {
	for i, key := range path {
		var next *yaml.Node
		for j := 0; j+1 < len(m.Content); j += 2 {
			if m.Content[j].Value == key {
				next = m.Content[j+1]
			}
		}
		if next == nil {
			return "", settingMissing, nil
		}
		if i == len(path)-1 {
			if next.Kind == yaml.ScalarNode && next.Tag == "!!bool" && strings.EqualFold(next.Value, "true") {
				return "", settingOn, nil
			}
			return valueText(next), settingOther, nil
		}
		if isNull(next) {
			return "", settingMissing, nil // "tasks:" with nothing under it
		}
		if next.Kind != yaml.MappingNode {
			return "", 0, fmt.Errorf("%s: line %d: %s must be a list of settings, e.g. %q", FileName, next.Line, strings.Join(path[:i+1], "."), key+": {"+path[i+1]+": true}")
		}
		m = next
	}
	return "", settingMissing, nil
}

// valueText is a value as the person wrote it, short.
func valueText(n *yaml.Node) string {
	if n.Kind == yaml.ScalarNode {
		if n.Value == "" {
			return "empty"
		}
		return n.Value
	}
	return "something else"
}

// set adds path: true under m, making the sections it needs.
func set(m *yaml.Node, path []string) error {
	for i, key := range path {
		var next *yaml.Node
		for j := 0; j+1 < len(m.Content); j += 2 {
			if m.Content[j].Value == key {
				next = m.Content[j+1]
			}
		}
		last := i == len(path)-1
		switch {
		case next == nil && last:
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
			return nil
		case next == nil:
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, next)
		case last:
			*next = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true", HeadComment: next.HeadComment, LineComment: next.LineComment}
			return nil
		case isNull(next):
			next.Kind, next.Tag, next.Value, next.Style = yaml.MappingNode, "!!map", "", 0
		}
		m = next
	}
	return nil
}

func encode(n *yaml.Node) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
