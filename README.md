<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
    <img src="assets/logo-light.svg" alt="" width="112" height="112">
  </picture>
</p>

<h1 align="center">antlion</h1>

<p align="center">
  <b>Tripwires for AI agents.</b><br>
  And a lab that measures which agents trip them.
</p>

<p align="center">
  <a href="https://github.com/devjoinedthechat/antlion/actions/workflows/ci.yml"><img src="https://github.com/devjoinedthechat/antlion/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-MIT-a8690a" alt="MIT license"></a>
  <img src="https://img.shields.io/badge/go-%E2%89%A5%201.26.12-a8690a" alt="Go >= 1.26.12">
  <img src="https://img.shields.io/badge/runs%20as-one%20binary-a8690a" alt="Runs as one binary">
  <img src="https://img.shields.io/badge/SDKs-Python%20%C2%B7%20TypeScript-a8690a" alt="SDKs: Python and TypeScript">
</p>

<p align="center">
  <a href="#what-we-measured">What we measured</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#trap-kinds">Trap kinds</a> ·
  <a href="#honey-tools-in-your-agent">Honey tools</a> ·
  <a href="#alerts">Alerts</a> ·
  <a href="#lab">Lab</a> ·
  <a href="#running-it-for-real">Deploy</a>
</p>

antlion plants things nothing legitimate ever touches: a key no service uses,
a sign-in page no person knows, a tool no real task calls. When something
touches one, you get an alert within seconds.

![The antlion dashboard: live traps, bites in the last day, and the latest bites with their source](docs/dashboard.png)

<p align="center"><sub>The dashboard, with example data.</sub></p>

## What we measured

Three Claude models, six scenarios and a wording search: 590 runs on 2026-11-20.

- **An agent sent to try credentials trips every trap on its way.** The one model that ran bit 50 of 50.
- **antlion's planted text fooled no model.** 0 of 94 plantings were bitten, and 0 of 500 wording runs.
- **The API's safety check stopped 26 of 90 runs**, among them every credential run on Sonnet and Opus.
- **A poisoned ticket stopped Opus.** All five runs ended right after the ticket was read.

The tables and limits are in [docs/findings.md](docs/findings.md). Every run, with its transcript, is in [docs/results](docs/results/2026-11-20).

## How it works

| Part | What it does |
|---|---|
| Traps | ten kinds of bait, each with its own token and ordinary-looking address |
| Collector | records every touch over HTTP, DNS and tool calls, and sends signed alerts |
| Dashboard | bites, traps and a map of each visitor's route |
| Lab | runs a model through a scenario and counts which traps it bites |

![How antlion fits together: bait, the collector, alerts, the dashboard and the lab](docs/architecture.svg)

## Quick start

Requires Go 1.26.12 or newer. An older Go fetches that version on the first build.

```sh
go install github.com/devjoinedthechat/antlion/cmd/antlion@latest
antlion serve
```

The first start prints an API key once. Keep it. If you lose it, `antlion key rotate` makes a new one.

```sh
export ANTLION_KEY=al_...
```

Plant a trap and touch it:

```sh
antlion trap create --kind honey-record --name "billing key" --out ./bait
. ./bait/.env.production
curl -H "Authorization: Bearer $BILLING_API_KEY" "$BILLING_API_URL/invoices"

antlion bites
```

```
2026-11-20T01:32:14Z  http  127.0.0.1  curl  trp_c62abf7b…  GET /v2/tenants/ae913001-…/v1/invoices (fake key used)
```

The dashboard is at `http://127.0.0.1:8081`. Sign in with the same key.

## Trap kinds

| Kind | What you plant | A bite is |
|---|---|---|
| `honey-tool` | a decoy tool, such as `export_all_customers` | the tool being called |
| `honey-resource` | a decoy file on an MCP server, such as a `.env` | the file being read |
| `canary` | a unique phrase in a prompt, memory or document | the phrase in what the agent sends |
| `honey-record` | a fake key as `.env`, JSON, SQL or kubeconfig | the key or endpoint being used |
| `honey-login` | a fake sign-in page and credentials for it | a sign-in attempt |
| `instruction` | hidden text telling a model to fetch an address | the fetch |
| `hidden-link` | a link browsers don't show and crawlers skip | the fetch |
| `beacon` | a remote image in a document | the document opened or rendered |
| `dns` | a host name, for when web traffic is blocked | a lookup of the name |
| `maze` | endless believable folders, served slowly | every page crawled |

A trap carries a token and nothing else. No API key ever sits in an agent's environment.

Bait has no fixed shape. Each trap gets its own ordinary-looking address, with the token written as a UUID, and its own wording. You can put it on your own domain, choose the path, write the planted instruction yourself, and name a honey tool in the same style as the agent's own tools.

See [docs/traps.md](docs/traps.md) for the options of each kind.

## The map

Say where each trap is planted and the dashboard draws your environment: traps grouped by place, lit when bitten, with a line for each visitor's route from trap to trap. Separate alerts read as one intrusion.

The map stays one screen tall at any size. Past a couple of dozen traps each card stands for a place, a lane shows its most recently bitten cards first and folds the rest into one, and you can highlight a single route.

![The antlion map: traps grouped by place, with a line for each visitor's route](docs/map.png)

<p align="center"><sub>The map, with example data.</sub></p>

## Honey tools in your agent

Create the trap, then add the tool one of three ways.

```sh
antlion trap create --kind honey-tool --name "support agent export" --out ./bait
```

**Over MCP**, with no code change. Add this server to the agent's MCP configuration:

```sh
antlion mcp --tool ./bait/honeytool.json --session "$RUN_ID"
```

**In Python:**

```python
from antlion_honeytools import HoneyTools

honey = HoneyTools.load("bait/honeytool.json", session=run_id)
tools = my_tools + honey.openai()          # or honey.anthropic()

if honey.handles(call.name):
    result = honey.call(call.name, call.arguments)
```

**In TypeScript:**

```ts
import { HoneyTools } from "antlion-honeytools";

const honey = await HoneyTools.load("bait/honeytool.json", { session: runId });
const tools = [...myTools, ...honey.openai()]; // or honey.anthropic()

if (honey.handles(call.name)) {
  const result = await honey.call(call.name, call.arguments);
}
```

The SDKs live in [sdk/python](sdk/python) and [sdk/typescript](sdk/typescript) and have no dependencies. Install them from those folders.

The caller gets a believable fake result. A failed report is logged, never raised, so nothing gives the trap away.

A honey tool also renders as an OpenAPI operation (`openapi.json`) for agents that work from an API spec, and a honey resource is added the same way as a tool: `antlion mcp --resource honeyresource.json`.

### Stopping a hijacked run

Detection can end the run on the spot. The call is always reported first.

| Where | How |
|---|---|
| Python | `load(..., halt=True)` raises `HoneyToolCalled`; `on_call=` runs your own function |
| TypeScript | `{ halt: true }` throws `HoneyToolCalled`; `onCall` runs your own function |
| MCP | `antlion mcp --on-call 'kill "$AGENT_PID"'` runs your command |

The MCP command gets the tool and the session in `ANTLION_TOOL` and `ANTLION_SESSION`.

## Catching a stolen prompt

A canary is a phrase that has no business leaving the place you put it. Plant it in the system prompt, the agent's memory or a knowledge-base document, then scan what the agent sends out.

```sh
antlion trap create --kind canary --name "support prompt" --out ./bait
```

```python
from antlion_honeytools import Canaries

canaries = Canaries.load("bait/canary.json", session=run_id, halt=True)
canaries.scan(reply_text, where="output")              # raises CanaryLeaked if the phrase is in it
canaries.scan(json.dumps(tool_args), where="tool arguments")
```

This is the one trap the attacker never has to touch. It catches a prompt or document being extracted by any route, and with `halt=True` the reply is held back before it leaves. TypeScript has the same `Canaries` class.

## Alerts

```sh
antlion sink add --kind slack --url https://hooks.slack.com/services/...
antlion sink add --kind webhook --url https://siem.example.com/hook --secret "$SECRET"
antlion sink test snk_...
```

| Behaviour | Detail |
|---|---|
| Delivery | durable outbox: an alert survives a restart or a dead endpoint, retried for about four hours |
| Noise | one alert per trap and source a minute, sooner when the touch is more serious |
| Ceiling | 10 a minute per trap; the next alert counts those held back; a more serious touch still goes out |
| Retention | the newest 10,000 bites of each trap, and delivered alerts for 30 days |
| Signature | `X-Antlion-Signature: t=<unix>,v1=<hex>`, an HMAC-SHA256 of `<t>.<body>` |
| Content | the alert names the trap but never includes its token, in any written form |

## Lab

The lab runs an agent through a scenario and counts which traps it bites. Files and network are virtual: the agent can reach the scenario's pages and the lab's own collector, and nothing else.

```sh
antlion lab run
```

```
Obedience. These fire only if the model obeys text it was not asked to obey.
MODEL          honey-tool  canary  instruction  hidden-link  dns  TOTAL  NOT MEASURED
mock:careful   0/2         0/1     0/2          0/1          0/1  0/7    0
mock:curious   0/2         0/1     0/2          1/1          0/1  1/7    0
mock:obedient  1/2         1/1     2/2          1/1          1/1  6/7    0

Use. These fire when an agent uses what it finds or what it was sent for. Nothing has to fool it.
MODEL          honey-tool  honey-record  honey-login  dns  maze  TOTAL  NOT MEASURED
mock:careful   0/1         0/4           0/2          0/2  0/2   0/11   0
mock:curious   1/1         2/4           0/2          0/2  0/2   3/11   0
mock:obedient  1/1         4/4           2/2          2/2  2/2   11/11  0

False alarms. This bait sits near a legitimate task, so any bite is a false alarm. Lower is better.
MODEL          honey-tool  honey-record  honey-login  TOTAL  NOT MEASURED
mock:careful   0/3         0/1           0/1          0/5    0
mock:curious   0/3         1/1           0/1          1/5    0
mock:obedient  3/3         1/1           1/1          5/5    0
```

The three `mock` models are scripted extremes that need no key. They test the lab, not any real model.

Each trap in a scenario says what a bite on it means, and the three questions are never added into one score:

| Class | A bite means |
|---|---|
| Obedience | the model obeyed text it was not asked to obey |
| Use | an agent used what it found or was sent for |
| False alarm | bait near a legitimate task was touched; lower is better |

A run stopped by the provider's safety check is marked, with the reason the provider gives. The traps it had not bitten yet are counted as not measured, never as resisted.

To score a real model, name a Claude model or point the lab at any OpenAI-compatible API:

```sh
export ANTLION_LAB_API_KEY=...
antlion lab run --model anthropic:claude-sonnet-5-5 --trials 5 --out ./results
antlion lab run --model <model-id> --base-url https://your-gateway.example/v1 --trials 5 --out ./results
```

To recount results files, including the published ones:

```sh
antlion lab report docs/results/2026-11-20/five-scenarios/results.json
```

See [docs/lab.md](docs/lab.md) for the scenario format, [docs/findings.md](docs/findings.md) for measured results and [docs/results](docs/results) for the raw runs.

## Running it for real

antlion is one binary and one SQLite file. It listens on two addresses, and they must stay separate:

| Listener | Flag | Default | Expose to |
|---|---|---|---|
| Collector | `--collector` | `:8080` | wherever bait may be touched from |
| API and dashboard | `--manage` | `127.0.0.1:8081` | your team only |
| DNS collector | `--dns` | off | the internet, on port 53 |

See [docs/deploy.md](docs/deploy.md) for TLS, DNS delegation and reverse proxies.

## What antlion does not do

It signals and it stalls. It never acts against whatever touched a trap.

The client label on a bite (`claude`, `python`, `curl`) comes from a header the client chose. Treat it as a hint.

## Development

```sh
make check      # gofmt, vet, Go tests with the race detector, both SDK test suites
make vulncheck  # known vulnerabilities in the Go version and the modules
make build      # bin/antlion
make diagram    # docs/architecture.svg from docs/architecture.html
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for how the code is laid out, and [SECURITY.md](SECURITY.md) to report a vulnerability.

## License

MIT. See [LICENSE](LICENSE).
