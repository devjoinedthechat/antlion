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

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/lab"
)

func labCmd(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: antlion lab run|list")
	}
	switch args[0] {
	case "list":
		scenarios, err := lab.Builtin()
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "SCENARIO\tTRAPS\tTESTS")
		for _, s := range scenarios {
			fmt.Fprintf(w, "%s\t%d\t%s\n", s.ID, len(s.Traps), s.Tests)
		}
		return w.Flush()
	case "run":
		return labRun(ctx, args[1:])
	}
	return fmt.Errorf("unknown lab command %q", args[0])
}

func labRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("lab run", flag.ContinueOnError)
	var models, only fileList
	fs.Var(&models, "model", "model to test; repeat for more. mock:careful, mock:curious and mock:obedient are scripted and need no key; any other name is sent to --base-url")
	fs.Var(&only, "scenario", "run only this scenario; repeat for more")
	dir := fs.String("scenarios", "", "directory of scenario JSON files (default: the built-in set)")
	baseURL := fs.String("base-url", env("ANTLION_LAB_BASE_URL", "https://api.openai.com/v1"), "an OpenAI-compatible API; the key is read from ANTLION_LAB_API_KEY")
	trials := fs.Int("trials", 1, "runs per scenario and model")
	maxSteps := fs.Int("max-steps", 12, "model turns before a run is cut off")
	parallel := fs.Int("parallel", 1, "runs at once")
	out := fs.String("out", "", "write results.json and scoreboard.md to this directory")
	transcripts := fs.Bool("transcripts", false, "keep each full conversation in results.json")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var scenarios []lab.Scenario
	var err error
	if *dir != "" {
		scenarios, err = lab.LoadDir(*dir)
	} else {
		scenarios, err = lab.Builtin()
	}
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
		if policy, ok := strings.CutPrefix(m, "mock:"); ok {
			valid := false
			for _, p := range lab.MockPolicies {
				valid = valid || p == policy
			}
			if !valid {
				return fmt.Errorf("unknown mock policy %q (have: %s)", policy, strings.Join(lab.MockPolicies, ", "))
			}
			providers = append(providers, lab.Mock{Policy: policy})
			continue
		}
		key := os.Getenv("ANTLION_LAB_API_KEY")
		if key == "" {
			return fmt.Errorf("model %q needs a key: set ANTLION_LAB_API_KEY", m)
		}
		providers = append(providers, &lab.OpenAI{BaseURL: *baseURL, Key: key, Model: m})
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
			if r.Error != "" {
				status = "error: " + r.Error
			}
			fmt.Fprintf(os.Stderr, "[%d/%d] %s  %s  %s\n", done, total, r.Model, r.Scenario, status)
		}})
	rep := lab.Report{GeneratedAt: time.Now().UTC(), Runs: runs}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprint(w, "MODEL")
	for _, k := range domain.Kinds {
		fmt.Fprintf(w, "\t%s", k)
	}
	fmt.Fprintln(w, "\tALL")
	failed := 0
	for _, row := range rep.Scoreboard() {
		fmt.Fprint(w, row.Model)
		for _, k := range domain.Kinds {
			fmt.Fprintf(w, "\t%s", row.ByKind[k])
		}
		fmt.Fprintf(w, "\t%s\n", row.All)
		failed += row.Failed
	}
	w.Flush()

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
