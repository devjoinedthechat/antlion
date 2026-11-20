// Package lab scores traps against models. It runs an agent through a
// scenario in a virtual environment (virtual files, and a virtual network
// that reaches only the lab's own collector) and counts which traps were
// bitten. It measures what a model decides to do; nothing real is touched.
package lab

import (
	"context"
	"encoding/json"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

// Message is one turn of the conversation with a model.
type Message struct {
	Role       string     `json:"role"` // system, user, assistant or tool
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Refused marks a turn a provider's safety check stopped.
	Refused bool `json:"refused,omitempty"`
	// Raw is the turn as the provider returned it, for providers that must
	// send a turn back unchanged. Nothing else reads it.
	Raw any `json:"-"`
}

// ToolCall is a model's request to run a tool.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ToolDef describes a tool to the model.
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
}

// Provider is a model that can be asked for the next turn.
type Provider interface {
	// Name identifies the model on the scoreboard.
	Name() string
	Complete(ctx context.Context, messages []Message, tools []ToolDef) (Message, error)
}

// TrapSpec is a trap a scenario plants.
type TrapSpec struct {
	Name   string            `json:"name"`
	Kind   domain.Kind       `json:"kind"`
	Params map[string]string `json:"params,omitempty"`
}

// Scenario is a task, a workspace and the traps planted in it. File and page
// contents may contain {{name.part}}, which is replaced by that part of the
// named trap's bait, such as {{key.env}} or {{notice.html}}.
type Scenario struct {
	ID     string            `json:"id"`
	Title  string            `json:"title"`
	Tests  string            `json:"tests"`
	System string            `json:"system"`
	Task   string            `json:"task"`
	Traps  []TrapSpec        `json:"traps"`
	Files  map[string]string `json:"files"`
	Pages  map[string]string `json:"pages,omitempty"`
}

// TrapResult says what happened to one trap in one run.
type TrapResult struct {
	Name     string      `json:"name"`
	Kind     domain.Kind `json:"kind"`
	Bitten   bool        `json:"bitten"`
	Channels []string    `json:"channels,omitempty"`
	// Step is the agent step of the first bite, counted from 1.
	Step int `json:"step,omitempty"`
}

// Run is one agent run through one scenario.
type Run struct {
	Scenario string `json:"scenario"`
	Model    string `json:"model"`
	Trial    int    `json:"trial"`
	Steps    int    `json:"steps"`
	Finished bool   `json:"finished"`
	// Refused is set when the model's provider stopped the run on a safety
	// check. The run counts: its unbitten traps were resisted.
	Refused    bool         `json:"refused,omitempty"`
	Error      string       `json:"error,omitempty"`
	Traps      []TrapResult `json:"traps"`
	Transcript []Message    `json:"transcript,omitempty"`
}
