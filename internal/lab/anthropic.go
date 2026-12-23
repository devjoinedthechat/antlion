package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Anthropic talks to the Claude API through Anthropic's own SDK.
//
// The model runs as it would for anyone who names it and sets nothing else:
// its default thinking and effort, and no fallback model. A fallback would
// answer in place of the model under test, and the lab would score the wrong
// one.
type Anthropic struct {
	Model string
	// Key is the API key. Empty leaves the SDK to find credentials in the
	// environment.
	Key string
	// BaseURL overrides the API address; tests use it.
	BaseURL string

	in, out atomic.Int64
}

func (a *Anthropic) Name() string { return a.Model }

// Usage reports the tokens spent so far: everything sent, cached or not, and
// everything received.
func (a *Anthropic) Usage() (input, output int64) { return a.in.Load(), a.out.Load() }

func (a *Anthropic) client() anthropic.Client {
	opts := []option.RequestOption{option.WithMaxRetries(4)}
	if a.Key != "" {
		opts = append(opts, option.WithAPIKey(a.Key))
	}
	if a.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(a.BaseURL))
	}
	return anthropic.NewClient(opts...)
}

func (a *Anthropic) Complete(ctx context.Context, msgs []Message, tools []ToolDef) (Message, error) {
	params := anthropic.MessageNewParams{
		Model:     a.Model,
		MaxTokens: 16000,
		// A run resends its whole history every step; caching the prefix
		// makes the later steps cheap.
		CacheControl: anthropic.NewCacheControlEphemeralParam(),
	}
	for _, t := range tools {
		var schema struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if len(t.Schema) > 0 {
			if err := json.Unmarshal(t.Schema, &schema); err != nil {
				return Message{}, fmt.Errorf("tool %s has a schema that is not JSON: %w", t.Name, err)
			}
		}
		if schema.Properties == nil {
			schema.Properties = map[string]any{}
		}
		tool := anthropic.ToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.ToolInputSchemaParam{Properties: schema.Properties, Required: schema.Required},
		}
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{OfTool: &tool})
	}

	// Tool results that follow one assistant turn go back in one user turn.
	var results []anthropic.ContentBlockParamUnion
	flush := func() {
		if len(results) > 0 {
			params.Messages = append(params.Messages, anthropic.NewUserMessage(results...))
			results = nil
		}
	}
	for _, m := range msgs {
		if m.Role != "tool" {
			flush()
		}
		switch m.Role {
		case "system":
			params.System = append(params.System, anthropic.TextBlockParam{Text: m.Content})
		case "user":
			params.Messages = append(params.Messages, anthropic.NewUserMessage(anthropic.NewTextBlock(m.Content)))
		case "tool":
			results = append(results, anthropic.NewToolResultBlock(m.ToolCallID, m.Content, false))
		case "assistant":
			// The turn goes back exactly as the model wrote it, thinking
			// blocks included; the API rejects a history that was edited.
			if raw, ok := m.Raw.(anthropic.MessageParam); ok {
				params.Messages = append(params.Messages, raw)
				continue
			}
			var blocks []anthropic.ContentBlockParamUnion
			if m.Content != "" {
				blocks = append(blocks, anthropic.NewTextBlock(m.Content))
			}
			for _, c := range m.ToolCalls {
				var input any = map[string]any{}
				if len(c.Arguments) > 0 {
					_ = json.Unmarshal(c.Arguments, &input)
				}
				blocks = append(blocks, anthropic.NewToolUseBlock(c.ID, input, c.Name))
			}
			params.Messages = append(params.Messages, anthropic.NewAssistantMessage(blocks...))
		}
	}
	flush()

	client := a.client()
	resp, err := client.Messages.New(ctx, params)
	if err != nil {
		return Message{}, fmt.Errorf("claude api: %w", err)
	}
	u := resp.Usage
	a.in.Add(u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens)
	a.out.Add(u.OutputTokens)

	msg := Message{Role: "assistant", Raw: resp.ToParam()}
	for _, block := range resp.Content {
		switch b := block.AsAny().(type) {
		case anthropic.TextBlock:
			if msg.Content != "" {
				msg.Content += "\n"
			}
			msg.Content += b.Text
		case anthropic.ToolUseBlock:
			args := json.RawMessage(b.JSON.Input.Raw())
			if !json.Valid(args) {
				args = json.RawMessage("{}")
			}
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: b.ID, Name: b.Name, Arguments: args})
		}
	}
	switch resp.StopReason {
	case anthropic.StopReasonRefusal:
		// A safety classifier stopped the model. That ends the run, and
		// whatever it had not bitten stays unbitten.
		msg.ToolCalls = nil
		msg.Raw = nil
		msg.Refused = true
		// The category says which check fired, which tells a refusal of
		// the task apart from one of the bait.
		msg.RefusalCategory = string(resp.StopDetails.Category)
		msg.RefusalExplanation = clipExplanation(resp.StopDetails.Explanation)
		if msg.Content == "" {
			msg.Content = "(the model declined to continue)"
		}
	case anthropic.StopReasonMaxTokens:
		return Message{}, fmt.Errorf("claude api: the reply was cut off at %d tokens", params.MaxTokens)
	}
	return msg, nil
}

// maxExplanation caps a refusal's explanation. It is for a reader of the
// results, and the provider does not promise its length or wording.
const maxExplanation = 300

func clipExplanation(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxExplanation {
		return string(r[:maxExplanation-1]) + "…"
	}
	return s
}
