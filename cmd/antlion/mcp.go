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
	"os/exec"
	"runtime"
	"time"

	"github.com/devjoinedthechat/antlion/internal/mcp"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

type fileList []string

func (f *fileList) String() string     { return "" }
func (f *fileList) Set(v string) error { *f = append(*f, v); return nil }

func mcpCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	var files, resourceFiles fileList
	fs.Var(&files, "tool", "a honeytool.json from `antlion trap create --kind honey-tool --out DIR`; repeat for more")
	fs.Var(&resourceFiles, "resource", "a honeyresource.json from `antlion trap create --kind honey-resource --out DIR`; repeat for more")
	name := fs.String("name", "internal-tools", "server name the agent sees; keep it unremarkable")
	session := fs.String("session", env("ANTLION_SESSION", ""), "label for this agent run, shown in alerts")
	onCall := fs.String("on-call", "", "shell command to run after a honey tool call is reported, such as one that ends the agent; it gets ANTLION_TOOL and ANTLION_SESSION")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(files)+len(resourceFiles) == 0 {
		return errors.New("give at least one --tool FILE or --resource FILE")
	}
	var resources []trap.HoneyResource
	for _, f := range resourceFiles {
		r, err := mcp.LoadResource(f)
		if err != nil {
			return err
		}
		resources = append(resources, r)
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
	srv := &mcp.Server{Tools: tools, Resources: resources, Name: *name, Version: version, Session: *session,
		Client: &http.Client{Timeout: 10 * time.Second}, Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	if *onCall != "" {
		srv.OnCall = func(tool, session string) {
			shell, flag := "sh", "-c"
			if runtime.GOOS == "windows" {
				shell, flag = "cmd", "/C"
			}
			cmd := exec.Command(shell, flag, *onCall)
			cmd.Env = append(os.Environ(), "ANTLION_TOOL="+tool, "ANTLION_SESSION="+session)
			cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr // stdout belongs to the protocol
			if err := cmd.Run(); err != nil {
				srv.Log.Error("on-call command failed", "err", err)
			}
		}
	}
	return srv.Serve(ctx, os.Stdin, os.Stdout)
}
