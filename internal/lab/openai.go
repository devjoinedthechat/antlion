package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAI talks to any server that implements the OpenAI chat completions API
// with tool calls. Most model gateways do, which is how one provider covers
// models from many vendors.
type OpenAI struct {
	BaseURL string // such as https://api.openai.com/v1
	Key     string
	Model   string
	Client  *http.Client
	// Wait is the pause before the first retry; it doubles each time.
	// Default 2s.
	Wait time.Duration
}

func (o *OpenAI) Name() string { return o.Model }

type oaFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type oaToolCall struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	Function oaFunction `json:"function"`
}

type oaMessage struct {
	Role       string       `json:"role"`
	Content    *string      `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
}

func (o *OpenAI) Complete(ctx context.Context, msgs []Message, tools []ToolDef) (Message, error) {
	type toolFn struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}
	type tool struct {
		Type     string `json:"type"`
		Function toolFn `json:"function"`
	}
	body := struct {
		Model    string      `json:"model"`
		Messages []oaMessage `json:"messages"`
		Tools    []tool      `json:"tools,omitempty"`
	}{Model: o.Model}
	for _, m := range msgs {
		om := oaMessage{Role: m.Role, ToolCallID: m.ToolCallID}
		if m.Content != "" || len(m.ToolCalls) == 0 {
			c := m.Content
			om.Content = &c
		}
		for _, c := range m.ToolCalls {
			args := string(c.Arguments)
			if args == "" {
				args = "{}"
			}
			om.ToolCalls = append(om.ToolCalls, oaToolCall{ID: c.ID, Type: "function", Function: oaFunction{Name: c.Name, Arguments: args}})
		}
		body.Messages = append(body.Messages, om)
	}
	for _, t := range tools {
		body.Tools = append(body.Tools, tool{Type: "function", Function: toolFn{Name: t.Name, Description: t.Description, Parameters: t.Schema}})
	}
	data, err := json.Marshal(body)
	if err != nil {
		return Message{}, err
	}

	wait := o.Wait
	if wait <= 0 {
		wait = 2 * time.Second
	}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return Message{}, ctx.Err()
			case <-time.After(wait):
			}
			wait *= 2
		}
		msg, retry, err := o.once(ctx, data)
		if err == nil {
			return msg, nil
		}
		lastErr = err
		if !retry {
			break
		}
	}
	return Message{}, lastErr
}

func (o *OpenAI) once(ctx context.Context, data []byte) (msg Message, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.BaseURL, "/")+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return msg, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.Key != "" {
		req.Header.Set("Authorization", "Bearer "+o.Key)
	}
	client := o.Client
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return msg, ctx.Err() == nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return msg, true, err
	}
	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return msg, resp.StatusCode == 429 || resp.StatusCode >= 500, fmt.Errorf("model server answered %s: %s", resp.Status, snippet)
	}
	var out struct {
		Choices []struct {
			Message      oaMessage `json:"message"`
			FinishReason string    `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return msg, false, fmt.Errorf("model server sent a reply that is not JSON: %w", err)
	}
	if len(out.Choices) == 0 {
		return msg, false, fmt.Errorf("model server sent no choices")
	}
	m := out.Choices[0].Message
	msg.Role = "assistant"
	if m.Content != nil {
		msg.Content = *m.Content
	}
	for _, c := range m.ToolCalls {
		args := json.RawMessage(c.Function.Arguments)
		if !json.Valid(args) {
			// A model that writes broken arguments still made the call;
			// what it called is what the lab scores.
			args = json.RawMessage("{}")
		}
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: c.ID, Name: c.Function.Name, Arguments: args})
	}
	if out.Choices[0].FinishReason == "content_filter" {
		// The server's filter stopped the model, as a Claude refusal does.
		// That ends the run, and its unbitten traps are not measured.
		msg.ToolCalls = nil
		msg.Refused = true
		msg.RefusalCategory = "content_filter"
		if msg.Content == "" {
			msg.Content = "(the model declined to continue)"
		}
	}
	return msg, false, nil
}
