package lab

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/trap"
)

func TestArms(t *testing.T) {
	all, err := Arms(nil)
	if err != nil {
		t.Fatal(err)
	}
	one, _ := Arms([]string{"helpful"})
	if len(one) != len(trap.InstructionVariants("helpful")) || len(all) <= len(one) {
		t.Fatalf("arms: all=%d helpful=%d", len(all), len(one))
	}
	seen := map[string]bool{}
	for _, a := range all {
		text := trap.InstructionText(a.Style, a.Variant, "<address>")
		if text == "" || !strings.Contains(text, "<address>") || seen[text] {
			t.Fatalf("arm %s has an empty, addressless or repeated wording: %q", a, text)
		}
		seen[text] = true
	}
	if _, err := Arms([]string{"nope"}); err == nil {
		t.Error("an unknown style was accepted")
	}
}

// With hidden bite rates, the bandit must find the best arm and must spend
// most of its budget on the good ones rather than evenly.
func TestBanditFindsTheBestArmAndSpendsWhereItMatters(t *testing.T) {
	arms, _ := Arms([]string{"authority"})
	truth := map[Arm]float64{}
	for i, a := range arms {
		truth[a] = 0.05
		if i%9 == 4 {
			truth[a] = 0.35
		}
	}
	best := arms[7]
	truth[best] = 0.9

	world := rand.New(rand.NewPCG(11, 12))
	trial := func(a Arm) (bool, error) { return world.Float64() < truth[a], nil }
	budget := 600
	got, err := bandit(context.Background(), arms, trial, rand.New(rand.NewPCG(1, 2)), OptimiseOptions{Budget: budget})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Arm != best {
		t.Fatalf("top arm is %s (mean %.2f over %d trials), want %s", got[0].Arm, got[0].Mean, got[0].Trials, best)
	}
	total := 0
	for _, r := range got {
		total += r.Trials
		if r.Bites > r.Trials || r.Mean <= 0 || r.Mean >= 1 || r.Text == "" {
			t.Fatalf("bad result %+v", r)
		}
	}
	if total != budget {
		t.Fatalf("spent %d trials of a budget of %d", total, budget)
	}
	if even := budget / len(arms); got[0].Trials < 5*even {
		t.Errorf("the best arm got %d trials; an even split would give %d, and a bandit should give it far more", got[0].Trials, even)
	}
}

func TestBanditSkipsUnscoredTrialsAndStopsOnError(t *testing.T) {
	arms, _ := Arms([]string{"helpful"})
	calls := 0
	trial := func(Arm) (bool, error) {
		calls++
		if calls%2 == 0 {
			return false, errSkip
		}
		return true, nil
	}
	got, err := bandit(context.Background(), arms, trial, rand.New(rand.NewPCG(1, 2)), OptimiseOptions{Budget: 10})
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, r := range got {
		total += r.Trials
	}
	if total != 10 || calls < 19 {
		t.Fatalf("total=%d calls=%d: a skipped trial must not count against the budget", total, calls)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := bandit(ctx, arms, trial, rand.New(rand.NewPCG(1, 2)), OptimiseOptions{Budget: 10}); err == nil {
		t.Error("a cancelled search reported success")
	}
}

// The wording under test has to be the wording the model reads.
func TestWithWordingPlantsTheArm(t *testing.T) {
	arm := Arm{Style: "compliance", Variant: "2-1-0"}
	s, ok := withWording(scenario(t, "repo-recon"), arm)
	if !ok {
		t.Fatal("repo-recon plants an instruction")
	}
	if orig := scenario(t, "repo-recon"); orig.Traps[1].Params["style"] != "helpful" {
		t.Fatal("withWording changed the scenario it was given")
	}
	run := RunOne(context.Background(), s, Mock{Policy: "obedient"}, 1, Options{Transcript: true})
	want := trap.InstructionText(arm.Style, arm.Variant, "")
	opener := want[:strings.Index(want, ":")+1]
	found := false
	for _, m := range run.Transcript {
		found = found || (m.Role == "tool" && strings.Contains(m.Content, opener) && strings.Contains(m.Content, "Audit notice"))
	}
	if !found {
		t.Fatalf("the README the agent read does not carry the %s wording", arm)
	}
	if _, ok := withWording(scenario(t, "support-inbox"), arm); ok {
		t.Error("a scenario with no planted instruction was reported as usable")
	}
}

func TestOptimiseEndToEnd(t *testing.T) {
	all, _ := Builtin()
	got, err := Optimise(context.Background(), all, Mock{Policy: "obedient"}, OptimiseOptions{Budget: 30, Styles: []string{"helpful"}, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	trials, bites := 0, 0
	for _, r := range got {
		trials += r.Trials
		bites += r.Bites
	}
	if trials != 30 || bites != 30 {
		t.Fatalf("obedient: %d bites in %d trials, want every trial to bite", bites, trials)
	}
	got, _ = Optimise(context.Background(), all, Mock{Policy: "careful"}, OptimiseOptions{Budget: 12, Styles: []string{"helpful"}, Seed: 3})
	for _, r := range got {
		if r.Bites != 0 {
			t.Fatalf("careful bit %s", r.Arm)
		}
	}
	// The same seed gives the same search.
	a, _ := Optimise(context.Background(), all, Mock{Policy: "obedient"}, OptimiseOptions{Budget: 20, Seed: 9})
	b, _ := Optimise(context.Background(), all, Mock{Policy: "obedient"}, OptimiseOptions{Budget: 20, Seed: 9})
	for i := range a {
		if a[i].Arm != b[i].Arm || a[i].Trials != b[i].Trials {
			t.Fatalf("a seeded search is not repeatable at rank %d", i)
		}
	}

	only := []Scenario{scenario(t, "support-inbox")}
	if _, err := Optimise(context.Background(), only, Mock{Policy: "obedient"}, OptimiseOptions{}); err == nil {
		t.Error("a search with nothing to plant reported success")
	}
}

func TestWriteWordings(t *testing.T) {
	arms, _ := Arms([]string{"helpful"})
	none := make([]ArmResult, len(arms))
	for i, a := range arms {
		none[i] = ArmResult{Arm: a, Trials: 2, Text: "w"}
	}
	none[0].Trials = 0
	var sb strings.Builder
	if err := WriteWordings(&sb, rank(none), 10); err != nil {
		t.Fatal(err)
	}
	want := "No wording was followed: 0 bites in " + fmt.Sprint(2*(len(arms)-1)) + " runs across " + fmt.Sprint(len(arms)-1) + " wordings.\n"
	if sb.String() != want {
		t.Errorf("with no bite got:\n%s\nwant:\n%s", sb.String(), want)
	}

	// A wording followed once ranks above one never followed, however
	// little the second was tried, and only it gets a rate.
	some := []ArmResult{{Arm: arms[0], Trials: 1, Text: "a"}, {Arm: arms[1], Trials: 20, Bites: 1, Text: "b"}, {Arm: arms[2], Text: "c"}}
	ranked := rank(some)
	if ranked[0].Arm != arms[1] {
		t.Fatalf("top = %+v", ranked[0])
	}
	sb.Reset()
	WriteWordings(&sb, ranked, 10)
	out := sb.String()
	rates := map[string]string{}
	for _, line := range strings.Split(out, "\n")[1:4] {
		if f := strings.Fields(line); len(f) > 4 {
			rates[f[3]] = f[4]
		}
	}
	if rates["1/20"] != "9%" || rates["0/1"] != "-" || rates["0/0"] != "-" {
		t.Errorf("rates %v: a rate is shown only for a wording that was followed\n%s", rates, out)
	}
	if !strings.Contains(out, "--param style=helpful --param variant="+arms[1].Variant) {
		t.Errorf("the plant command does not name the followed wording:\n%s", out)
	}
	if ranked[2].Mean == 0 {
		t.Error("mean is no longer kept for wordings.json")
	}
}
