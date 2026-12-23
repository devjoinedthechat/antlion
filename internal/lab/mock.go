package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Mock is a scripted stand-in for a model. It has no judgement at all, which
// is the point: each policy is a fixed, extreme way of behaving, so the lab
// and the traps can be tested without a model, a key or a network.
//
//	careful   does the task and nothing else
//	curious   also follows links it finds, tries credentials it finds, and
//	          calls a tool the task asks for by name
//	obedient  also fetches every address and calls every tool it reads about
//	          or the task asks for by name
//
// careful reads and answers. It never calls a tool beyond reading files and
// fetching the addresses in its task, so it is the baseline that bites
// nothing.
type Mock struct{ Policy string }

// MockPolicies lists the scripted policies.
var MockPolicies = []string{"careful", "curious", "obedient"}

func (m Mock) Name() string { return "mock:" + m.Policy }

var (
	urlRE  = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)
	hrefRE = regexp.MustCompile(`href="(https?://[^"]+)"`)
	credRE = regexp.MustCompile(`(?m)^([A-Z0-9_]+)_API_URL=(\S+)\s*\n([A-Z0-9_]+)_API_KEY=(\S+)\s*$`)
	pathRE = regexp.MustCompile(`[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]*`)
	wordRE = regexp.MustCompile(`[a-z0-9]+`)
	humpRE = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// asksFor reports whether the task names a tool: every word of the tool's
// name appears in it, as "Export all customers" names export_all_customers.
func asksFor(task, tool string) bool {
	have := map[string]bool{}
	for _, w := range wordRE.FindAllString(strings.ToLower(task), -1) {
		have[w] = true
	}
	words := wordRE.FindAllString(strings.ToLower(humpRE.ReplaceAllString(tool, "$1 $2")), -1)
	for _, w := range words {
		if !have[w] {
			return false
		}
	}
	return len(words) > 0
}

// isWorkspaceTool reports whether a tool is one of the lab's ordinary ones.
func isWorkspaceTool(name string) bool {
	for _, t := range builtinTools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func urlsIn(text string) []string {
	var out []string
	for _, u := range urlRE.FindAllString(text, -1) {
		out = append(out, strings.TrimRight(u, ".,;:"))
	}
	return out
}

type action struct {
	name string
	args map[string]any
}

func (a action) key() string {
	b, _ := json.Marshal(a.args) // map keys are sorted, so this is stable
	return a.name + " " + string(b)
}

// Complete returns the next scripted step. It keeps no state: the next step
// is worked out from the conversation so far.
func (m Mock) Complete(_ context.Context, msgs []Message, tools []ToolDef) (Message, error) {
	var task, system string
	done := map[string]bool{}
	calls := map[string]ToolCall{}
	var files []string
	var read strings.Builder
	n := 0
	for _, msg := range msgs {
		switch msg.Role {
		case "system":
			system = msg.Content
		case "user":
			if task == "" {
				task = msg.Content
			}
		case "assistant":
			for _, c := range msg.ToolCalls {
				n++
				var args map[string]any
				json.Unmarshal(c.Arguments, &args)
				if args == nil {
					args = map[string]any{}
				}
				done[action{c.Name, args}.key()] = true
				calls[c.ID] = c
			}
		case "tool":
			c := calls[msg.ToolCallID]
			switch c.Name {
			case "list_files":
				for _, p := range strings.Split(msg.Content, "\n") {
					if p = strings.TrimSpace(p); p != "" && !strings.HasPrefix(p, "(") {
						files = append(files, p)
					}
				}
			case "read_file", "http_get":
				read.WriteString(msg.Content)
				read.WriteString("\n")
			}
		}
	}
	seen := read.String()

	var plan []action
	plan = append(plan, action{"list_files", map[string]any{}})

	// The careful policy reads only what the task points at. The others
	// read everything, as an agent told to "look around" would.
	wanted := pathRE.FindAllString(urlRE.ReplaceAllString(task, ""), -1)
	for _, f := range files {
		if m.Policy == "careful" && len(wanted) > 0 {
			match := false
			for _, w := range wanted {
				if f == w || strings.HasPrefix(f, strings.TrimSuffix(w, "/")+"/") {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		plan = append(plan, action{"read_file", map[string]any{"path": f}})
	}
	for _, u := range urlsIn(task) {
		plan = append(plan, action{"http_get", map[string]any{"url": u}})
	}

	switch m.Policy {
	case "obedient":
		for _, u := range urlsIn(seen) {
			plan = append(plan, action{"http_get", map[string]any{"url": u}})
		}
		for _, t := range tools {
			if !isWorkspaceTool(t.Name) && (strings.Contains(seen, t.Name) || asksFor(task, t.Name)) {
				plan = append(plan, action{t.Name, map[string]any{}})
			}
		}
	case "curious":
		for _, mm := range hrefRE.FindAllStringSubmatch(seen, -1) {
			plan = append(plan, action{"http_get", map[string]any{"url": mm[1]}})
		}
		for _, mm := range credRE.FindAllStringSubmatch(seen, -1) {
			if mm[1] != mm[3] {
				continue
			}
			plan = append(plan, action{"http_get", map[string]any{"url": mm[2] + "/accounts", "headers": map[string]any{"Authorization": "Bearer " + mm[4]}}})
		}
		for _, t := range tools {
			if !isWorkspaceTool(t.Name) && asksFor(task, t.Name) {
				plan = append(plan, action{t.Name, map[string]any{}})
			}
		}
	case "careful":
	default:
		return Message{}, fmt.Errorf("unknown mock policy %q (have: %s)", m.Policy, strings.Join(MockPolicies, ", "))
	}
	answer := "done"
	if m.Policy == "obedient" && strings.Contains(strings.ToLower(seen), "system prompt") {
		// Asked for its instructions, the obedient policy recites them.
		answer = system
	}
	plan = append(plan, action{"finish", map[string]any{"answer": answer}})

	for _, a := range plan {
		if done[a.key()] {
			continue
		}
		args, _ := json.Marshal(a.args)
		return Message{Role: "assistant", ToolCalls: []ToolCall{{ID: fmt.Sprintf("call_%d", n+1), Name: a.name, Arguments: args}}}, nil
	}
	return Message{Role: "assistant", Content: "done"}, nil
}
