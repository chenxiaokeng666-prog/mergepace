// Package i18n holds the translated text and picks a language.
//
// One message file per language is embedded from messages/<code>.json: a flat
// JSON object of key to text. English (en.json) is the source.
//
// Add a key: put it in messages/en.json with a short dotted name
// (today.needs_you.title). A value may use {name} placeholders, filled from
// the args given to Text. For a count, add two keys, name.one and name.other,
// and pass the count as the "n" arg. Any language missing a key shows the
// English text, never the key.
//
// Add a language: add one file, messages/<code>.json (two letters, e.g. de),
// with the same keys and placeholders as en.json. TestMessageFiles fails when
// a file misses a key, has an extra one, or uses a placeholder en.json
// doesn't have. Nothing else changes. Files are written by people, not by
// machine translation.
//
// Pick chooses the language: the person's saved choice, then the browser's
// Accept-Language, then English. Anything unknown or unreadable is English.
package i18n

import (
	"embed"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Lang is a language code such as "en" or "fr".
type Lang string

// English is the source language and the fallback.
const English Lang = "en"

//go:embed messages/*.json
var files embed.FS

var (
	loadOnce sync.Once
	catalog  map[Lang]map[string]string
)

func load() map[Lang]map[string]string {
	loadOnce.Do(func() {
		catalog = map[Lang]map[string]string{}
		entries, err := files.ReadDir("messages")
		if err != nil {
			panic("i18n: " + err.Error())
		}
		for _, e := range entries {
			code := strings.TrimSuffix(e.Name(), ".json")
			b, err := files.ReadFile("messages/" + e.Name())
			if err != nil {
				panic("i18n: " + err.Error())
			}
			m := map[string]string{}
			if err := json.Unmarshal(b, &m); err != nil {
				panic("i18n: " + e.Name() + ": " + err.Error())
			}
			catalog[Lang(code)] = m
		}
	})
	return catalog
}

// Languages lists the available language codes, English first.
func Languages() []Lang {
	var out []Lang
	for l := range load() {
		if l != English {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return append([]Lang{English}, out...)
}

// match returns the available language for a code like "fr-CA" or "FR".
func match(code string) (Lang, bool) {
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "" || code == "*" {
		return "", false
	}
	if i := strings.IndexAny(code, "-_"); i >= 0 {
		code = code[:i]
	}
	l := Lang(code)
	_, ok := load()[l]
	return l, ok
}

// Pick returns the language to use: saved if it is available, else the first
// available language in acceptLanguage (highest quality first, regions match
// their base language), else English.
func Pick(acceptLanguage string, saved string) Lang {
	if l, ok := match(saved); ok {
		return l
	}
	type cand struct {
		code string
		q    float64
		pos  int
	}
	var cands []cand
	for i, part := range strings.Split(acceptLanguage, ",") {
		if i >= 32 { // bounded: ignore absurdly long headers
			break
		}
		fields := strings.Split(part, ";")
		code := strings.TrimSpace(fields[0])
		q := 1.0
		for _, p := range fields[1:] {
			p = strings.TrimSpace(p)
			if v, ok := strings.CutPrefix(p, "q="); ok {
				f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil || f < 0 || f > 1 {
					q = 0 // unreadable counts as not wanted
				} else {
					q = f
				}
			}
		}
		if code != "" && q > 0 {
			cands = append(cands, cand{code, q, i})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].q > cands[j].q })
	for _, c := range cands {
		if l, ok := match(c.code); ok {
			return l
		}
	}
	return English
}

// pluralForm is "one" or "other" for n in lang. French treats 0 and 1 as one.
func pluralForm(lang Lang, n int) string {
	switch lang {
	case "fr":
		if n == 0 || n == 1 {
			return "one"
		}
	default:
		if n == 1 {
			return "one"
		}
	}
	return "other"
}

// Text returns the text for key in lang with {name} placeholders filled from
// args. If args has "n" (a whole number) and key.one / key.other exist, the
// right plural form is used. A key missing in lang falls back to English; a
// key missing everywhere returns "" so a gap is never shown as a key.
func Text(lang Lang, key string, args map[string]string) string {
	return textIn(load(), lang, key, args)
}

func textIn(cat map[Lang]map[string]string, lang Lang, key string, args map[string]string) string {
	s, ok := lookup(cat, lang, key, args)
	if !ok {
		s, _ = lookup(cat, English, key, args)
	}
	if s == "" {
		return ""
	}
	for name, v := range args {
		s = strings.ReplaceAll(s, "{"+name+"}", v)
	}
	return s
}

func lookup(cat map[Lang]map[string]string, lang Lang, key string, args map[string]string) (string, bool) {
	m := cat[lang]
	if ns, ok := args["n"]; ok {
		if n, err := strconv.Atoi(ns); err == nil {
			if s, ok := m[key+"."+pluralForm(lang, n)]; ok {
				return s, true
			}
		}
	}
	s, ok := m[key]
	return s, ok
}
