package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/devjoinedthechat/antlion/internal/api"
	"github.com/devjoinedthechat/antlion/internal/store"
)

const keyUsage = `Usage:
  antlion key rotate [--db FILE] [--project ID]

rotate gives the project a new API key and prints it once. The old key stops
working at once, and every dashboard session signed in with it ends. It works
on the database file, so it also works while the server runs.
`

func keyCmd(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "rotate" {
		fmt.Fprint(os.Stderr, keyUsage)
		return errors.New("key: the only subcommand is rotate")
	}
	return keyRotate(ctx, args[1:], os.Stdout)
}

func keyRotate(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("key rotate", flag.ContinueOnError)
	db := fs.String("db", env("ANTLION_DB", "antlion.db"), "path of the SQLite database")
	project := fs.String("project", "", "project whose key to replace; needed only when there are several")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Opening a missing path would create an empty database, and a key for
	// it would be no use to anyone.
	if _, err := os.Stat(*db); err != nil {
		return fmt.Errorf("no database at %s: %w", *db, err)
	}
	st, err := store.OpenSQLite(*db)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()

	id := *project
	if id == "" {
		projects, err := st.Projects(ctx)
		if err != nil {
			return err
		}
		switch len(projects) {
		case 0:
			return errors.New("the database has no project yet: start the server once to create one")
		case 1:
			id = projects[0].ID
		default:
			return errors.New("the database has several projects: choose one with --project")
		}
	}
	key, err := api.RotateKey(ctx, st, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no project %q", id)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "New API key, shown this once:\n\n    %s\n\nThe old key and every dashboard session signed in with it no longer work.\n", key)
	return nil
}
