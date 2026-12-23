# Contributing

## Setting up

```sh
make check
```

It needs Go 1.26.12 or newer, Python 3.9 or newer and Node 22.18 or newer. Nothing in it needs a network, a model or a key.

## Where things are

| Path | Holds |
|---|---|
| `cmd/antlion/` | the command line: one file per subcommand |
| `internal/trap/` | the ten trap kinds and what each renders |
| `internal/collector/` | the HTTP and DNS collectors, the maze, the bite pipeline |
| `internal/alert/` | the alert outbox, Slack and signed webhooks |
| `internal/store/` | the `Store` interface and its SQLite form |
| `internal/api/`, `internal/ui/` | the management API and the dashboard |
| `internal/mcp/` | the MCP server for honey tools and resources |
| `internal/lab/` | scenarios, the agent loop, model providers, the wording search |
| `sdk/` | the Python and TypeScript honey-tool libraries |

## Rules for changes

- **Bait has no fixed shape.** A trap is recognised by its token and nothing else. Do not add a path, header or phrase that every trap shares.
- **A request without a live token answers like any missing page.** The collector must not be tellable from an empty web server.
- **Nothing typed into a honey login is stored** beyond the username and whether the planted password was used.
- **The lab touches nothing real.** Its files and network are virtual; a new tool for the agent stays inside them.
- **A new trap kind comes with** its render, its collector behaviour, a test of each, a row in `docs/traps.md` and a place in a lab scenario where one fits.
- **The SDKs keep no dependencies.**

## Lab results

A new row for [docs/findings.md](docs/findings.md) is welcome. Scripted `mock` runs are not findings.

- Run with `--transcripts --out <dir>` and add the folder under `docs/results/<date>/`, so every number can be recounted with `antlion lab report`.
- Give the models, the date, the command and the trial count.
- Report stopped and failed runs as they are. A trap in a stopped run was not measured.
- Read the transcripts before you publish them. They hold what the model wrote, and nothing from your machine or account belongs in them.

## Commits

Run `make check` before you push. Keep API keys and unread lab output out of commits; `lab-results/` is ignored for that reason.
