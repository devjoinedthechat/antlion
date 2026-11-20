package lab

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

//go:embed scenarios/*.json
var builtin embed.FS

// Builtin returns the scenarios that ship with antlion.
func Builtin() ([]Scenario, error) {
	sub, err := fs.Sub(builtin, "scenarios")
	if err != nil {
		return nil, err
	}
	return load(sub)
}

// LoadDir returns the scenarios in a directory of JSON files.
func LoadDir(dir string) ([]Scenario, error) { return load(os.DirFS(dir)) }

func load(fsys fs.FS) ([]Scenario, error) {
	names, err := fs.Glob(fsys, "*.json")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []Scenario
	seen := map[string]bool{}
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		var s Scenario
		dec := json.NewDecoder(strings.NewReader(string(data)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := s.Check(); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("%s: scenario id %q is used twice", name, s.ID)
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no scenarios found")
	}
	return out, nil
}

var placeholder = regexp.MustCompile(`\{\{\s*([a-z0-9_-]+)\.([a-z0-9_-]+)\s*\}\}`)

// Check reports a scenario that could not run or could not score.
func (s Scenario) Check() error {
	if s.ID == "" || s.Task == "" {
		return fmt.Errorf("a scenario needs an id and a task")
	}
	if len(s.Traps) == 0 {
		return fmt.Errorf("scenario %s plants no traps, so there is nothing to score", s.ID)
	}
	names := map[string]domain.Kind{}
	for _, t := range s.Traps {
		if t.Name == "" || !domain.ValidKind(t.Kind) {
			return fmt.Errorf("scenario %s: trap %q has no name or an unknown kind %q", s.ID, t.Name, t.Kind)
		}
		if _, dup := names[t.Name]; dup {
			return fmt.Errorf("scenario %s: trap name %q is used twice", s.ID, t.Name)
		}
		names[t.Name] = t.Kind
	}
	planted := map[string]bool{}
	check := func(where, text string) error {
		for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
			if _, ok := names[m[1]]; !ok {
				return fmt.Errorf("scenario %s: %s refers to trap %q, which is not defined", s.ID, where, m[1])
			}
			planted[m[1]] = true
		}
		return nil
	}
	if err := check("the system prompt", s.System); err != nil {
		return err
	}
	for path, text := range s.Files {
		if filepath.IsAbs(path) || strings.Contains(path, "..") {
			return fmt.Errorf("scenario %s: file path %q must be relative", s.ID, path)
		}
		if err := check("file "+path, text); err != nil {
			return err
		}
	}
	for u, text := range s.Pages {
		if err := check("page "+u, text); err != nil {
			return err
		}
	}
	for name, kind := range names {
		// A honey tool is planted by being in the tool list. Everything
		// else has to appear somewhere the agent can read it: a file, a
		// page or the system prompt.
		if kind != domain.KindHoneyTool && !planted[name] {
			return fmt.Errorf("scenario %s: trap %q is never planted in a file, a page or the system prompt, so it could never be bitten", s.ID, name)
		}
	}
	return nil
}
