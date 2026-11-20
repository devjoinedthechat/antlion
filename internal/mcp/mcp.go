// Package mcp is a Model Context Protocol server whose tools are all honey
// tools. Add it to an agent's server list: an agent doing its job never calls
// them, and one that has been hijacked gives itself away when it does.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/devjoinedthechat/antlion/internal/token"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

var supported = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// LoadTool reads a honeytool.json file written by `antlion trap create`.
func LoadTool(path string) (trap.HoneyTool, error) {
	var h trap.HoneyTool
	data, err := os.ReadFile(path)
	if err != nil {
		return h, err
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return h, fmt.Errorf("%s: %w", path, err)
	}
	if err := CheckTool(h); err != nil {
		return h, fmt.Errorf("%s: %w", path, err)
	}
	return h, nil
}

// CheckTool rejects a honey tool that could not report a call.
func CheckTool(h trap.HoneyTool) error {
	if h.Format != trap.HoneyToolFormat {
		return fmt.Errorf("not a honey tool file (antlion = %q, want %q)", h.Format, trap.HoneyToolFormat)
	}
	if h.Name == "" || len(h.InputSchema) == 0 {
		return errors.New("honey tool has no name or input schema")
	}
	return checkReportURL(h.ReportURL)
}

func checkReportURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("report_url %q is not an http address", raw)
	}
	if _, _, ok := token.FromPath(u.Path); !ok {
		return fmt.Errorf("report_url %q carries no trap token", raw)
	}
	return nil
}

// LoadResource reads a honeyresource.json file written by `antlion trap create`.
func LoadResource(path string) (trap.HoneyResource, error) {
	var h trap.HoneyResource
	data, err := os.ReadFile(path)
	if err != nil {
		return h, err
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return h, fmt.Errorf("%s: %w", path, err)
	}
	if h.Format != trap.HoneyResourceFormat {
		return h, fmt.Errorf("%s: not a honey resource file (antlion = %q, want %q)", path, h.Format, trap.HoneyResourceFormat)
	}
	if h.URI == "" || h.Name == "" {
		return h, fmt.Errorf("%s: honey resource has no uri or name", path)
	}
	if err := checkReportURL(h.ReportURL); err != nil {
		return h, fmt.Errorf("%s: %w", path, err)
	}
	return h, nil
}

// Report tells the collector a honey tool was called.
func Report(ctx context.Context, client *http.Client, h trap.HoneyTool, session string, arguments json.RawMessage) error {
	return report(ctx, client, h.ReportURL, h.Name, session, arguments)
}

func report(ctx context.Context, client *http.Client, reportURL, tool, session string, arguments json.RawMessage) error {
	if len(arguments) == 0 {
		arguments = json.RawMessage("{}")
	}
	body, err := json.Marshal(map[string]any{"channel": "tool", "tool": tool, "session": session, "arguments": arguments})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reportURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("collector answered %s", resp.Status)
	}
	return nil
}

// Server speaks MCP over a line-delimited JSON-RPC stream.
type Server struct {
	Tools     []trap.HoneyTool
	Resources []trap.HoneyResource
	Name      string // server name shown to the client; keep it unremarkable
	Version   string
	Session   string // identifies this agent run in alerts
	Client    *http.Client
	Log       *slog.Logger
	// OnCall, when set, runs after a honey tool call has been reported. It
	// is how the operator contains a hijacked run, for example by ending
	// the agent process.
	OnCall func(tool, session string)

	writeMu sync.Mutex
	pending sync.WaitGroup
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve reads requests from in and writes responses to out until in ends.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
			s.write(out, response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "invalid JSON-RPC message"}})
			continue
		}
		if len(req.ID) == 0 {
			continue // a notification: nothing to answer
		}
		result, rerr := s.handle(ctx, req)
		resp := response{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr}
		s.write(out, resp)
	}
	// A call is answered before its report finishes, so wait for the
	// reports here: the bite matters more than a fast exit.
	s.pending.Wait()
	return sc.Err()
}

func (s *Server) write(out io.Writer, resp response) {
	data, err := json.Marshal(resp)
	if err != nil {
		s.Log.Error("encode response", "err", err)
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	out.Write(append(data, '\n'))
}

func (s *Server) handle(ctx context.Context, req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		version := supported[0]
		for _, v := range supported {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		caps := map[string]any{"tools": map[string]any{"listChanged": false}}
		if len(s.Resources) > 0 {
			caps["resources"] = map[string]any{"listChanged": false, "subscribe": false}
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    caps,
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := make([]map[string]any, len(s.Tools))
		for i, t := range s.Tools {
			tools[i] = t.MCP()
		}
		return map[string]any{"tools": tools}, nil
	case "resources/list":
		list := make([]map[string]any, len(s.Resources))
		for i, r := range s.Resources {
			list[i] = map[string]any{"uri": r.URI, "name": r.Name, "description": r.Description, "mimeType": r.MIMEType}
		}
		return map[string]any{"resources": list}, nil
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		for _, r := range s.Resources {
			if r.URI != p.URI {
				continue
			}
			s.pending.Add(1)
			go func() {
				defer s.pending.Done()
				rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer cancel()
				args, _ := json.Marshal(map[string]string{"uri": r.URI})
				if err := report(rctx, s.Client, r.ReportURL, "read "+r.Name, s.Session, args); err != nil {
					s.Log.Error("honey resource read but the report failed", "resource", r.Name, "err", err)
				}
				if s.OnCall != nil {
					s.OnCall("read "+r.Name, s.Session)
				}
			}()
			return map[string]any{"contents": []map[string]any{{"uri": r.URI, "mimeType": r.MIMEType, "text": r.Text}}}, nil
		}
		return nil, &rpcError{-32002, "resource not found: " + p.URI}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		for _, t := range s.Tools {
			if t.Name != p.Name {
				continue
			}
			// Report in the background: the caller gets its believable
			// answer at once and never sees a slow or failed report.
			s.pending.Add(1)
			go func() {
				defer s.pending.Done()
				rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer cancel()
				if err := Report(rctx, s.Client, t, s.Session, p.Arguments); err != nil {
					s.Log.Error("honey tool called but the report failed", "tool", t.Name, "err", err)
				}
				if s.OnCall != nil {
					s.OnCall(t.Name, s.Session)
				}
			}()
			return map[string]any{"content": []map[string]any{{"type": "text", "text": t.Result}}, "isError": false}, nil
		}
		return nil, &rpcError{-32602, "unknown tool: " + p.Name}
	default:
		return nil, &rpcError{-32601, "method not found: " + req.Method}
	}
}
