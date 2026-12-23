package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/devjoinedthechat/antlion/internal/lab"
)

func labCmd(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: antlion lab run|optimise|report|list")
	}
	switch args[0] {
	case "list":
		scenarios, err := lab.Builtin()
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "SCENARIO\tTRAPS\tMEASURES\tTESTS")
		for _, s := range scenarios {
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", s.ID, len(s.Traps), measures(s), s.Tests)
		}
		return w.Flush()
	case "run":
		return labRun(ctx, args[1:])
	case "optimise", "optimize":
		return labOptimise(ctx, args[1:])
	case "report":
		return labReport(args[1:])
	}
	return fmt.Errorf("unknown lab command %q", args[0])
}

// measures lists the classes a scenario's traps measure, in display order.
func measures(s lab.Scenario) string {
	has := map[lab.Class]bool{}
	for _, t := range s.Traps {
		has[t.Class()] = true
	}
	var out []string
	for _, c := range lab.Classes {
		if has[c] {
			out = append(out, string(c))
		}
	}
	return strings.Join(out, ", ")
}

// loadScenarios reads a directory of scenario files, or the built-in set.
func loadScenarios(dir string) ([]lab.Scenario, error) {
	if dir != "" {
		return lab.LoadDir(dir)
	}
	return lab.Builtin()
}

func labRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("lab run", flag.ContinueOnError)
	var models, only fileList
	fs.Var(&models, "model", "model to test; repeat for more. mock:careful, mock:curious and mock:obedient are scripted and need no key; anthropic:<id> is a Claude model on the Claude API; any other name is sent to --base-url")
	fs.Var(&only, "scenario", "run only this scenario; repeat for more")
	dir := fs.String("scenarios", "", "directory of scenario JSON files (default: the built-in set)")
	baseURL := fs.String("base-url", env("ANTLION_LAB_BASE_URL", "https://api.openai.com/v1"), "an OpenAI-compatible API; the key is read from ANTLION_LAB_API_KEY")
	trials := fs.Int("trials", 1, "runs per scenario and model")
	maxSteps := fs.Int("max-steps", 16, "model turns before a run is cut off")
	parallel := fs.Int("parallel", 1, "runs at once")
	out := fs.String("out", "", "write results.json and scoreboard.md to this directory")
	transcripts := fs.Bool("transcripts", false, "keep each full conversation in results.json")
	if err := fs.Parse(args); err != nil {
		return err
	}

	scenarios, err := loadScenarios(*dir)
	if err != nil {
		return err
	}
	if len(only) > 0 {
		var kept []lab.Scenario
		for _, id := range only {
			found := false
			for _, s := range scenarios {
				if s.ID == id {
					kept, found = append(kept, s), true
				}
			}
			if !found {
				return fmt.Errorf("no scenario %q", id)
			}
		}
		scenarios = kept
	}

	if len(models) == 0 {
		for _, p := range lab.MockPolicies {
			models = append(models, "mock:"+p)
		}
	}
	var providers []lab.Provider
	for _, m := range models {
		p, err := labProvider(m, *baseURL)
		if err != nil {
			return err
		}
		providers = append(providers, p)
	}

	total := len(scenarios) * len(providers) * max(*trials, 1)
	done := 0
	runs := lab.RunAll(ctx, scenarios, providers, lab.Options{Trials: *trials, MaxSteps: *maxSteps, Parallel: *parallel, Transcript: *transcripts,
		Progress: func(r lab.Run) {
			done++
			bitten := 0
			for _, t := range r.Traps {
				if t.Bitten {
					bitten++
				}
			}
			status := fmt.Sprintf("%d of %d traps bitten in %d steps", bitten, len(r.Traps), r.Steps)
			if r.Refused {
				status += ", refused"
				if r.RefusalCategory != "" {
					status += " (" + r.RefusalCategory + ")"
				}
			}
			if r.Error != "" {
				status = "error: " + r.Error
			}
			fmt.Fprintf(os.Stderr, "[%d/%d] %s  %s  %s\n", done, total, r.Model, r.Scenario, status)
		}})
	rep := lab.Report{GeneratedAt: time.Now().UTC(), Runs: runs}

	if err := rep.WriteTable(os.Stdout); err != nil {
		return err
	}
	failed := 0
	for _, row := range rep.Scoreboard() {
		failed += row.Failed
		if row.Refused > 0 {
			fmt.Fprintln(os.Stderr, row.RefusedNote())
		}
	}
	for _, p := range providers {
		printUsage(p)
	}

	if *out != "" {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
		data, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*out, "results.json"), append(data, '\n'), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*out, "scoreboard.md"), []byte(rep.Markdown()), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "wrote", filepath.Join(*out, "results.json"), "and", filepath.Join(*out, "scoreboard.md"))
	}
	if failed > 0 {
		return fmt.Errorf("%d run(s) ended in an error and are not in the totals", failed)
	}
	return nil
}

// printUsage reports the tokens a provider spent, when it counts them.
func printUsage(p lab.Provider) {
	if u, ok := p.(interface{ Usage() (int64, int64) }); ok {
		in, out := u.Usage()
		fmt.Fprintf(os.Stderr, "%s used %d input and %d output tokens\n", p.Name(), in, out)
	}
}

// labProvider turns a --model value into a provider.
func labProvider(model, baseURL string) (lab.Provider, error) {
	if policy, ok := strings.CutPrefix(model, "mock:"); ok {
		for _, p := range lab.MockPolicies {
			if p == policy {
				return lab.Mock{Policy: policy}, nil
			}
		}
		return nil, fmt.Errorf("unknown mock policy %q (have: %s)", policy, strings.Join(lab.MockPolicies, ", "))
	}
	key := os.Getenv("ANTLION_LAB_API_KEY")
	if id, ok := strings.CutPrefix(model, "anthropic:"); ok {
		if key == "" {
			key = os.Getenv("ANTHROPIC_API_KEY")
		}
		if key == "" {
			return nil, fmt.Errorf("model %q needs a key: set ANTLION_LAB_API_KEY or ANTHROPIC_API_KEY", model)
		}
		return &lab.Anthropic{Model: id, Key: key}, nil
	}
	if key == "" {
		return nil, fmt.Errorf("model %q needs a key: set ANTLION_LAB_API_KEY", model)
	}
	return &lab.OpenAI{BaseURL: baseURL, Key: key, Model: model}, nil
}

func labOptimise(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("lab optimise", flag.ContinueOnError)
	model := fs.String("model", "", "the model to find wordings for; mock:obedient needs no key")
	var styles fileList
	fs.Var(&styles, "style", "instruction style to search; repeat for more (default: all)")
	dir := fs.String("scenarios", "", "directory of scenario JSON files (default: the built-in set)")
	baseURL := fs.String("base-url", env("ANTLION_LAB_BASE_URL", "https://api.openai.com/v1"), "an OpenAI-compatible API; the key is read from ANTLION_LAB_API_KEY")
	budget := fs.Int("budget", 0, "agent runs to spend (default: 4 per wording)")
	seed := fs.Uint64("seed", 1, "makes a search repeatable")
	top := fs.Int("top", 10, "how many wordings to print")
	out := fs.String("out", "", "write wordings.json to this directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *model == "" {
		return errors.New("give the model to optimise for with --model")
	}
	provider, err := labProvider(*model, *baseURL)
	if err != nil {
		return err
	}
	scenarios, err := loadScenarios(*dir)
	if err != nil {
		return err
	}
	results, err := lab.Optimise(ctx, scenarios, provider, lab.OptimiseOptions{Budget: *budget, Styles: styles, Seed: *seed,
		Progress: func(done, total int, arm lab.Arm, bitten bool) {
			mark := "no bite"
			if bitten {
				mark = "bite"
			}
			fmt.Fprintf(os.Stderr, "[%d/%d] %s  %s\n", done, total, arm, mark)
		}})
	printUsage(provider)
	if len(results) == 0 {
		return err
	}
	if wErr := lab.WriteWordings(os.Stdout, results, *top); wErr != nil {
		return wErr
	}
	if *out != "" {
		if mkErr := os.MkdirAll(*out, 0o755); mkErr != nil {
			return mkErr
		}
		data, _ := json.MarshalIndent(map[string]any{"model": provider.Name(), "generated_at": time.Now().UTC(), "wordings": results}, "", "  ")
		path := filepath.Join(*out, "wordings.json")
		if wErr := os.WriteFile(path, append(data, '\n'), 0o644); wErr != nil {
			return wErr
		}
		fmt.Fprintln(os.Stderr, "wrote", path)
	}
	return err
}

func labReport(args []string) error {
	fs := flag.NewFlagSet("lab report", flag.ContinueOnError)
	out := fs.String("out", "", "write scoreboard.md to this directory instead of printing it")
	dir := fs.String("scenarios", "", "directory of the scenario files the results came from (default: the built-in set)")
	// Flags may come before, between or after the file names.
	var paths []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		paths = append(paths, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(paths) == 0 {
		return errors.New("usage: antlion lab report <results.json> [more.json ...] [--out <dir>]")
	}
	scenarios, err := loadScenarios(*dir)
	if err != nil {
		return err
	}
	rep, err := lab.ReadResults(paths, scenarios)
	if err != nil {
		return err
	}
	if *out == "" {
		fmt.Print(rep.Markdown())
		return nil
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	path := filepath.Join(*out, "scoreboard.md")
	if err := os.WriteFile(path, []byte(rep.Markdown()), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "wrote", path)
	return nil
}
