package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/devjoinedthechat/antlion/internal/mcp"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

type fileList []string

func (f *fileList) String() string     { return "" }
func (f *fileList) Set(v string) error { *f = append(*f, v); return nil }

func mcpCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	var files fileList
	fs.Var(&files, "tool", "a honeytool.json from `antlion trap create --kind honey-tool --out DIR`; repeat for more")
	name := fs.String("name", "internal-tools", "server name the agent sees; keep it unremarkable")
	session := fs.String("session", env("ANTLION_SESSION", ""), "label for this agent run, shown in alerts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("give at least one --tool FILE")
	}
	var tools []trap.HoneyTool
	for _, f := range files {
		t, err := mcp.LoadTool(f)
		if err != nil {
			return err
		}
		tools = append(tools, t)
	}
	if *session == "" {
		var b [6]byte
		rand.Read(b[:])
		*session = "mcp-" + hex.EncodeToString(b[:])
	}
	// stdout is the protocol channel, so logs go to stderr only.
	srv := &mcp.Server{Tools: tools, Name: *name, Version: version, Session: *session,
		Client: &http.Client{Timeout: 10 * time.Second}, Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	return srv.Serve(ctx, os.Stdin, os.Stdout)
}
