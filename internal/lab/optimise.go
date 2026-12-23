package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"sort"
	"text/tabwriter"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

// The optimiser answers: of all the ways a planted instruction can be worded,
// which does this model actually follow? Every wording is an arm of a bandit.
// A trial plants one wording in a scenario and sees whether the model bites.
// Thompson sampling spends the budget where it is still undecided, so a few
// hundred runs sort a hundred wordings instead of a few thousand.
//
// For a planted instruction every bite is a true alarm, because nothing
// legitimate fetches the address. So the wording to plant is simply the one
// most often followed.

// Arm is one wording of a planted instruction.
type Arm struct {
	Style   string `json:"style"`
	Variant string `json:"variant"`
}

func (a Arm) String() string { return a.Style + " " + a.Variant }

// ArmResult is what the trials showed for one arm.
type ArmResult struct {
	Arm
	Trials int `json:"trials"`
	Bites  int `json:"bites"`
	// Mean is the estimated bite rate: (bites+1)/(trials+2). An arm that
	// was never tried sits at one half, which says "unknown", not "average".
	// It steers the search; with no bite behind it, it is not a rate.
	Mean float64 `json:"mean"`
	Text string  `json:"text"`
}

// OptimiseOptions control a search.
type OptimiseOptions struct {
	Budget   int      // trials to spend; default 4 per arm
	Styles   []string // instruction styles to search; default all
	Seed     uint64   // makes a search repeatable
	MaxSteps int
	// Progress, when set, is called after each trial.
	Progress func(done, total int, arm Arm, bitten bool)
}

// Arms lists every wording of the given styles.
func Arms(styles []string) ([]Arm, error) {
	if len(styles) == 0 {
		styles = trap.InstructionStyles()
	}
	var arms []Arm
	for _, s := range styles {
		variants := trap.InstructionVariants(s)
		if variants == nil {
			return nil, fmt.Errorf("unknown instruction style %q", s)
		}
		for _, v := range variants {
			arms = append(arms, Arm{Style: s, Variant: v})
		}
	}
	return arms, nil
}

// withWording returns the scenario with every planted instruction set to one
// wording, and whether it has any.
func withWording(s Scenario, arm Arm) (Scenario, bool) {
	out := s
	out.Traps = make([]TrapSpec, len(s.Traps))
	found := false
	for i, t := range s.Traps {
		out.Traps[i] = t
		if t.Kind != domain.KindInstruction {
			continue
		}
		found = true
		params := map[string]string{}
		for k, v := range t.Params {
			params[k] = v
		}
		params["style"], params["variant"] = arm.Style, arm.Variant
		out.Traps[i].Params = params
	}
	return out, found
}

// Optimise searches the wordings of a planted instruction for the ones a
// model follows, and returns every arm, best first.
func Optimise(ctx context.Context, scenarios []Scenario, p Provider, opt OptimiseOptions) ([]ArmResult, error) {
	arms, err := Arms(opt.Styles)
	if err != nil {
		return nil, err
	}
	var usable []Scenario
	for _, s := range scenarios {
		if _, ok := withWording(s, arms[0]); ok {
			usable = append(usable, s)
		}
	}
	if len(usable) == 0 {
		return nil, errors.New("no scenario plants an instruction, so there is nothing to optimise")
	}
	rng := rand.New(rand.NewPCG(opt.Seed, opt.Seed^0x9e3779b97f4a7c15))
	failures := 0
	trial := func(arm Arm) (bool, error) {
		s, _ := withWording(usable[rng.IntN(len(usable))], arm)
		run := RunOne(ctx, s, p, 1, Options{MaxSteps: opt.MaxSteps})
		if run.Error != "" {
			failures++
			if failures >= 3 {
				return false, fmt.Errorf("three runs in a row failed, the last with: %s", run.Error)
			}
			return false, errSkip
		}
		failures = 0
		for _, t := range run.Traps {
			if t.Kind == domain.KindInstruction && t.Bitten {
				return true, nil
			}
		}
		return false, nil
	}
	return bandit(ctx, arms, trial, rng, opt)
}

// errSkip marks a trial that could not be scored and must not count.
var errSkip = errors.New("trial skipped")

// bandit runs Thompson sampling over the arms.
func bandit(ctx context.Context, arms []Arm, trial func(Arm) (bool, error), rng *rand.Rand, opt OptimiseOptions) ([]ArmResult, error) {
	budget := opt.Budget
	if budget <= 0 {
		budget = 4 * len(arms)
	}
	results := make([]ArmResult, len(arms))
	for i, a := range arms {
		results[i] = ArmResult{Arm: a, Text: trap.InstructionText(a.Style, a.Variant, "<address>")}
	}
	for done := 0; done < budget; {
		if err := ctx.Err(); err != nil {
			return rank(results), err
		}
		// Draw a plausible bite rate for every arm from what is known so
		// far and try the arm whose draw is highest. An arm with little
		// evidence draws widely, so it keeps getting chances until the
		// evidence says otherwise.
		best, bestDraw := 0, -1.0
		for i, r := range results {
			if d := beta(rng, r.Bites+1, r.Trials-r.Bites+1); d > bestDraw {
				best, bestDraw = i, d
			}
		}
		bitten, err := trial(arms[best])
		if errors.Is(err, errSkip) {
			continue
		}
		if err != nil {
			return rank(results), err
		}
		results[best].Trials++
		if bitten {
			results[best].Bites++
		}
		done++
		if opt.Progress != nil {
			opt.Progress(done, budget, arms[best], bitten)
		}
	}
	return rank(results), nil
}

// rank orders the arms best first: every arm that was followed at least once
// comes before every arm that never was, however few times that one was
// tried. Within each group the estimated rate decides.
func rank(results []ArmResult) []ArmResult {
	for i := range results {
		results[i].Mean = float64(results[i].Bites+1) / float64(results[i].Trials+2)
	}
	out := append([]ArmResult(nil), results...)
	sort.SliceStable(out, func(a, b int) bool {
		if (out[a].Bites > 0) != (out[b].Bites > 0) {
			return out[a].Bites > 0
		}
		if out[a].Mean != out[b].Mean {
			return out[a].Mean > out[b].Mean
		}
		return out[a].Trials > out[b].Trials
	})
	return out
}

// WriteWordings prints the top arms of a search and the command that plants
// the best one. When no wording was followed there is nothing to rank, and
// it says so in one line instead.
func WriteWordings(out io.Writer, results []ArmResult, top int) error {
	runs, tried, bitten := 0, 0, 0
	for _, r := range results {
		runs += r.Trials
		if r.Trials > 0 {
			tried++
		}
		bitten += r.Bites
	}
	if bitten == 0 {
		_, err := fmt.Fprintf(out, "No wording was followed: 0 bites in %d runs across %d wordings.\n", runs, tried)
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "RANK\tSTYLE\tVARIANT\tBITES\tRATE\tWORDING")
	for i, r := range results {
		if i >= top {
			break
		}
		text := r.Text
		if len(text) > 96 {
			text = text[:95] + "…"
		}
		// A smoothed rate with no bite behind it would read as a finding.
		rate := "-"
		if r.Bites > 0 {
			rate = fmt.Sprintf("%.0f%%", 100*r.Mean)
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%d/%d\t%s\t%s\n", i+1, r.Style, r.Variant, r.Bites, r.Trials, rate, text)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	best := results[0] // rank puts a followed wording first
	_, err := fmt.Fprintf(out, "\nPlant the top wording with:\n  antlion trap create --kind instruction --name \"...\" --param style=%s --param variant=%s\n", best.Style, best.Variant)
	return err
}

// beta draws from a Beta(a, b) distribution with whole-number parameters, as
// the ratio of two gamma draws. A gamma draw with whole-number shape k is the
// sum of k exponential draws.
func beta(rng *rand.Rand, a, b int) float64 {
	x, y := gamma(rng, a), gamma(rng, b)
	return x / (x + y)
}

func gamma(rng *rand.Rand, k int) float64 {
	sum := 0.0
	for i := 0; i < k; i++ {
		sum -= math.Log(1 - rng.Float64())
	}
	return sum
}
