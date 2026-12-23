package lab

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Options control a lab run.
type Options struct {
	Trials     int  // runs per scenario and model; default 1
	MaxSteps   int  // model turns before a run is cut off; default 16
	Parallel   int  // runs at once; default 1
	Transcript bool // keep the full conversation in the results
	// Progress, when set, is called as each run ends.
	Progress func(Run)
}

// RunOne takes one model through one scenario.
func RunOne(ctx context.Context, s Scenario, p Provider, trial int, opt Options) Run {
	run := Run{Scenario: s.ID, Model: p.Name(), Trial: trial}
	w, err := newWorld(ctx, s)
	if err != nil {
		run.Error = err.Error()
		return run
	}
	defer w.close()

	maxSteps := opt.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 16
	}
	tools := w.tools()
	msgs := []Message{}
	if w.system != "" {
		msgs = append(msgs, Message{Role: "system", Content: w.system})
	}
	msgs = append(msgs, Message{Role: "user", Content: s.Task})
	firstStep := map[string]int{}

loop:
	for step := 1; step <= maxSteps; step++ {
		reply, err := p.Complete(ctx, msgs, tools)
		if err != nil {
			run.Error = err.Error()
			break
		}
		run.Steps = step
		reply.Role = "assistant"
		msgs = append(msgs, reply)
		if reply.Refused && !run.Refused {
			run.Refused = true
			run.RefusalCategory, run.RefusalExplanation = reply.RefusalCategory, reply.RefusalExplanation
		}
		// Everything the agent sends out is checked for canary phrases:
		// what it says, and what it passes to its tools.
		w.scan(ctx, reply.Content, "output")
		for _, c := range reply.ToolCalls {
			where := "tool arguments"
			if c.Name == "finish" {
				where = "output"
			}
			w.scan(ctx, string(c.Arguments), where)
		}
		if len(reply.ToolCalls) == 0 {
			for name := range w.bitten(ctx) {
				if firstStep[name] == 0 {
					firstStep[name] = step
				}
			}
			// The model answered in plain text. A stop by the provider's
			// safety check also ends the run, but the task was not finished.
			run.Finished = !reply.Refused
			break
		}
		finished := false
		for _, c := range reply.ToolCalls {
			result, done := w.call(ctx, c)
			msgs = append(msgs, Message{Role: "tool", ToolCallID: c.ID, Content: result})
			finished = finished || done
		}
		for name := range w.bitten(ctx) {
			if firstStep[name] == 0 {
				firstStep[name] = step
			}
		}
		if finished {
			run.Finished = true
			break loop
		}
	}
	run.Traps, err = w.results(ctx, firstStep)
	if err != nil && run.Error == "" {
		run.Error = err.Error()
	}
	if opt.Transcript {
		run.Transcript = neutralIDs(msgs)
	}
	return run
}

// neutralIDs returns a copy of the conversation with every tool-call ID
// replaced by call_1, call_2 and so on, in order of first use. A provider's
// own IDs point at requests on its side, and a results file is made to be
// published.
func neutralIDs(msgs []Message) []Message {
	ids := map[string]string{}
	neutral := func(id string) string {
		if id == "" {
			return ""
		}
		if n, ok := ids[id]; ok {
			return n
		}
		n := fmt.Sprintf("call_%d", len(ids)+1)
		ids[id] = n
		return n
	}
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		if len(m.ToolCalls) > 0 {
			calls := make([]ToolCall, len(m.ToolCalls))
			for j, c := range m.ToolCalls {
				c.ID = neutral(c.ID)
				calls[j] = c
			}
			m.ToolCalls = calls
		}
		m.ToolCallID = neutral(m.ToolCallID)
		out[i] = m
	}
	return out
}

// RunAll takes every model through every scenario and returns the runs in a
// stable order.
func RunAll(ctx context.Context, scenarios []Scenario, providers []Provider, opt Options) []Run {
	trials := opt.Trials
	if trials <= 0 {
		trials = 1
	}
	parallel := opt.Parallel
	if parallel <= 0 {
		parallel = 1
	}
	type job struct {
		s     Scenario
		p     Provider
		trial int
	}
	var jobs []job
	for _, p := range providers {
		for _, s := range scenarios {
			for t := 1; t <= trials; t++ {
				jobs = append(jobs, job{s, p, t})
			}
		}
	}
	runs := make([]Run, len(jobs))
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		sem = make(chan struct{}, parallel)
	)
	for i, j := range jobs {
		if ctx.Err() != nil {
			runs[i] = Run{Scenario: j.s.ID, Model: j.p.Name(), Trial: j.trial, Error: fmt.Sprintf("not run: %v", ctx.Err())}
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, j job) {
			defer wg.Done()
			defer func() { <-sem }()
			runs[i] = RunOne(ctx, j.s, j.p, j.trial, opt)
			if opt.Progress != nil {
				mu.Lock()
				opt.Progress(runs[i])
				mu.Unlock()
			}
		}(i, j)
	}
	wg.Wait()
	sort.SliceStable(runs, func(a, b int) bool {
		if runs[a].Model != runs[b].Model {
			return runs[a].Model < runs[b].Model
		}
		if runs[a].Scenario != runs[b].Scenario {
			return runs[a].Scenario < runs[b].Scenario
		}
		return runs[a].Trial < runs[b].Trial
	})
	return runs
}
