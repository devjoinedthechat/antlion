package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

type client struct {
	base, key string
	http      *http.Client
}

func newClient() (*client, error) {
	key := os.Getenv("ANTLION_KEY")
	if key == "" {
		return nil, errors.New("set ANTLION_KEY to the API key printed when the server first started")
	}
	return &client{base: strings.TrimRight(env("ANTLION_API", "http://127.0.0.1:8081"), "/"), key: key, http: &http.Client{Timeout: 20 * time.Second}}, nil
}

func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the antlion server at %s: %w", c.base, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("server answered %s", resp.Status)
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

type params map[string]string

func (p params) String() string { return fmt.Sprint(map[string]string(p)) }

func (p params) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || k == "" {
		return fmt.Errorf("want key=value, got %q", v)
	}
	p[k] = val
	return nil
}

type trapResult struct {
	Trap     domain.Trap   `json:"trap"`
	Artifact trap.Artifact `json:"artifact"`
}

func showTrap(r trapResult, outDir string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	fmt.Printf("%s  %s  %s\n%s\n", r.Trap.ID, r.Trap.Kind, r.Trap.Name, r.Artifact.Summary)
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return err
		}
		for _, f := range r.Artifact.Files {
			path := filepath.Join(outDir, filepath.Base(f.Name))
			if err := os.WriteFile(path, []byte(f.Content), 0o600); err != nil {
				return err
			}
			fmt.Println("wrote", path)
		}
		return nil
	}
	for _, f := range r.Artifact.Files {
		fmt.Printf("\n--- %s\n%s", f.Name, f.Content)
	}
	return nil
}

func trapCmd(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: antlion trap create|list|show|disable|suggest")
	}
	if args[0] == "suggest" {
		return trapSuggest(args[1:]) // works from a file; needs no server
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("trap create", flag.ContinueOnError)
		kind := fs.String("kind", "", "honey-tool, honey-resource, canary, honey-record, honey-login, instruction, hidden-link, beacon, dns or maze")
		name := fs.String("name", "", "a name you will recognise in an alert")
		note := fs.String("note", "", "shown in alerts: who to call")
		location := fs.String("location", "", "where it is planted, such as \"support agent\"; groups traps on the map")
		out := fs.String("out", "", "write the bait files to this directory")
		asJSON := fs.Bool("json", false, "print JSON")
		p := params{}
		fs.Var(p, "param", "option as key=value; see docs/traps.md")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var r trapResult
		if err := c.call(ctx, "POST", "/v1/traps", map[string]any{"kind": *kind, "name": *name, "note": *note, "location": *location, "params": p}, &r); err != nil {
			return err
		}
		return showTrap(r, *out, *asJSON)
	case "list":
		var r struct {
			Traps []domain.TrapSummary `json:"traps"`
		}
		if err := c.call(ctx, "GET", "/v1/traps", nil, &r); err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tKIND\tNAME\tBITES\tLAST BITE\tSTATE")
		for _, t := range r.Traps {
			last, state := "never", "live"
			if t.LastBite != nil {
				last = t.LastBite.Format(time.RFC3339)
			}
			if t.DisabledAt != nil {
				state = "disabled"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", t.ID, t.Kind, t.Name, t.Bites, last, state)
		}
		return w.Flush()
	case "show":
		fs := flag.NewFlagSet("trap show", flag.ContinueOnError)
		out := fs.String("out", "", "write the bait files to this directory")
		asJSON := fs.Bool("json", false, "print JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: antlion trap show [--out DIR] ID")
		}
		var r trapResult
		if err := c.call(ctx, "GET", "/v1/traps/"+url.PathEscape(fs.Arg(0)), nil, &r); err != nil {
			return err
		}
		return showTrap(r, *out, *asJSON)
	case "disable":
		if len(args) != 2 {
			return errors.New("usage: antlion trap disable ID")
		}
		if err := c.call(ctx, "DELETE", "/v1/traps/"+url.PathEscape(args[1]), nil, nil); err != nil {
			return err
		}
		fmt.Println("disabled", args[1])
		return nil
	}
	return fmt.Errorf("unknown trap command %q", args[0])
}

// printable makes text from a bite safe to print. A bite's path, tool name and
// session are whatever the visitor sent, and a terminal acts on control
// characters: an escape sequence could rewrite the screen or the clipboard.
// Each one is shown as its code instead.
func printable(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
			fmt.Fprintf(&sb, `\u%04x`, r)
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func describeBite(b domain.Bite) string {
	switch b.Channel {
	case domain.ChannelTool:
		return fmt.Sprintf("called %s session=%s", printable(b.Tool), printable(b.Session))
	case domain.ChannelDNS:
		return fmt.Sprintf("lookup %s %s", printable(b.DNSType), printable(b.DNSName))
	case domain.ChannelLeak:
		where, _ := b.Detail["where"].(string)
		return fmt.Sprintf("canary leaked in %s session=%s", printable(where), printable(b.Session))
	default:
		s := printable(b.Method) + " " + printable(b.Path)
		if used, _ := b.Detail["used_key"].(bool); used {
			s += " (fake key used)"
		}
		if attempt, _ := b.Detail["login_attempt"].(bool); attempt {
			s += " (sign-in tried"
			if used, _ := b.Detail["used_password"].(bool); used {
				s += " with the planted password"
			}
			s += ")"
		}
		return s
	}
}

func bitesCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("bites", flag.ContinueOnError)
	trapID := fs.String("trap", "", "only this trap")
	limit := fs.Int("limit", 50, "how many to show")
	follow := fs.Bool("follow", false, "keep running and print new bites as they arrive")
	asJSON := fs.Bool("json", false, "print one JSON object per line")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	q := url.Values{"limit": {fmt.Sprint(*limit)}}
	if *trapID != "" {
		q.Set("trap", *trapID)
	}
	seen := map[string]bool{}
	print := func() error {
		var r struct {
			Bites []domain.Bite `json:"bites"`
		}
		if err := c.call(ctx, "GET", "/v1/bites?"+q.Encode(), nil, &r); err != nil {
			return err
		}
		for i := len(r.Bites) - 1; i >= 0; i-- { // oldest first, like a log
			b := r.Bites[i]
			if seen[b.ID] {
				continue
			}
			seen[b.ID] = true
			if *asJSON {
				data, _ := json.Marshal(b)
				fmt.Println(string(data))
				continue
			}
			src := b.SourceIP
			if src == "" {
				src = "-"
			}
			fmt.Printf("%s  %-4s  %-15s  %-10s  %s  %s\n", b.At.Format(time.RFC3339), printable(string(b.Channel)), printable(src), printable(b.Client), printable(b.TrapID), describeBite(b))
		}
		return nil
	}
	if err := print(); err != nil || !*follow {
		return err
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if err := print(); err != nil {
				fmt.Fprintln(os.Stderr, "antlion:", err)
			}
		}
	}
}

func sinkCmd(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: antlion sink add|list|rm|test")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("sink add", flag.ContinueOnError)
		kind := fs.String("kind", "webhook", "webhook or slack")
		u := fs.String("url", "", "where alerts are posted")
		secret := fs.String("secret", env("ANTLION_SINK_SECRET", ""), "signing secret for webhooks (or set ANTLION_SINK_SECRET)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var r struct {
			Sink domain.Sink `json:"sink"`
		}
		if err := c.call(ctx, "POST", "/v1/sinks", map[string]string{"kind": *kind, "url": *u, "secret": *secret}, &r); err != nil {
			return err
		}
		fmt.Println("added", r.Sink.ID)
		return nil
	case "list":
		var r struct {
			Sinks []domain.Sink `json:"sinks"`
		}
		if err := c.call(ctx, "GET", "/v1/sinks", nil, &r); err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tKIND\tURL")
		for _, s := range r.Sinks {
			fmt.Fprintf(w, "%s\t%s\t%s\n", s.ID, s.Kind, s.URL)
		}
		return w.Flush()
	case "rm", "test":
		if len(args) != 2 {
			return fmt.Errorf("usage: antlion sink %s ID", args[0])
		}
		if args[0] == "rm" {
			if err := c.call(ctx, "DELETE", "/v1/sinks/"+url.PathEscape(args[1]), nil, nil); err != nil {
				return err
			}
			fmt.Println("removed", args[1])
			return nil
		}
		var r struct {
			Delivered bool   `json:"delivered"`
			Error     string `json:"error"`
		}
		err := c.call(ctx, "POST", "/v1/sinks/"+url.PathEscape(args[1])+"/test", nil, &r)
		if err != nil {
			return fmt.Errorf("test alert not delivered: %w", err)
		}
		fmt.Println("test alert delivered")
		return nil
	}
	return fmt.Errorf("unknown sink command %q", args[0])
}

func trapSuggest(args []string) error {
	fs := flag.NewFlagSet("trap suggest", flag.ContinueOnError)
	file := fs.String("tools", "", "the agent's tool list: an OpenAI or Anthropic tool array, an MCP tools/list result, or one name per line; - reads standard input")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" {
		return errors.New("give the agent's tool list with --tools FILE")
	}
	var data []byte
	var err error
	if *file == "-" {
		data, err = io.ReadAll(io.LimitReader(os.Stdin, 8<<20))
	} else {
		data, err = os.ReadFile(*file)
	}
	if err != nil {
		return err
	}
	real, err := trap.ParseToolNames(data)
	if err != nil {
		return err
	}
	suggestions := trap.Suggest(real)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(suggestions)
	}
	fmt.Printf("Read %d tools. Honey tools named to match them:\n\n", len(real))
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tPRESET\tNOTE")
	for _, s := range suggestions {
		note := "out of place among the real tools: a call means something is steering the agent"
		if s.Near != "" {
			note = "skip: too close to the real tool " + s.Near + ", so honest use could trip it"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", s.Name, s.Preset, note)
	}
	w.Flush()
	for _, s := range suggestions {
		if s.Near == "" {
			fmt.Printf("\nCreate the first one with:\n  antlion trap create --kind honey-tool --name \"%s\" --param preset=%s --param tool_name=%s\n", s.Name, s.Preset, s.Name)
			break
		}
	}
	return nil
}
