// Command antlion plants tripwires for AI agents and tells you when one is touched.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

// version is set at build time with -ldflags "-X main.version=…".
var version = "dev"

const usage = `antlion: tripwires for AI agents

Usage:
  antlion serve                 run the collector, API and dashboard
  antlion trap create|list|show|disable
  antlion bites                 list bites, or --follow them live
  antlion sink add|list|rm|test alert destinations
  antlion mcp --tool FILE       serve honey tools to an agent over MCP
  antlion lab COMMAND           score traps against models: run, report, optimise, list
  antlion key rotate            replace the API key and end dashboard sessions
  antlion version

Run "antlion <command> -h" for the flags of a command.
Client commands read ANTLION_API (default http://127.0.0.1:8081) and ANTLION_KEY.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "antlion:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("no command given")
	}
	switch args[0] {
	case "serve":
		return serve(ctx, args[1:])
	case "trap":
		return trapCmd(ctx, args[1:])
	case "bites":
		return bitesCmd(ctx, args[1:])
	case "sink":
		return sinkCmd(ctx, args[1:])
	case "mcp":
		return mcpCmd(ctx, args[1:])
	case "lab":
		return labCmd(ctx, args[1:])
	case "key":
		return keyCmd(ctx, args[1:])
	case "version", "--version", "-v":
		fmt.Println("antlion", version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}
