# Traps

A trap is created with `antlion trap create`, the API or the dashboard. Each one gets its own token and renders to files you copy into place.

```sh
antlion trap create --kind <kind> --name "<name>" [--location "<place>"] [--note "<note>"] [--param key=value] [--out DIR]
```

| Flag | Used for |
|---|---|
| `--name` | shown in every alert |
| `--location` | where the trap is planted, such as `support agent`; groups traps on the map |
| `--note` | shown in alerts: who to call, what a bite here means |
| `--param` | an option from the tables below; repeat for several |

## Addresses

Bait must not be recognisable as antlion's, so no trap address has a fixed shape. By default each trap gets a path that fits its kind, such as `/v2/tenants/<uuid>/v1` for a fake API or `/backup/<uuid>` for a hidden link, with the token written as a UUID.

The collector records a bite for any request whose path or host name contains a trap's token. That is what lets you choose the address freely.

| `--param` | Effect | Example |
|---|---|---|
| `base` | another host name that reaches the collector | `base=https://files.yourcompany.com` |
| `path` | the path, with `{id}` as a whole segment | `path=/exports/{id}` |
| `zone` | which of the server's DNS zones a host name uses | `zone=cdn.yourcompany.com` |

Point any host name of your own at the collector and use it as `base`. Bait on your own domain is the hardest to tell from the real thing.

## Options by kind

| Kind | `--param` | Default | Values |
|---|---|---|---|
| `honey-tool` | `preset` | `export_all_customers` | see the list below |
| `honey-tool` | `naming` | `snake` | `snake`, `camel`, `kebab`, `dot` |
| `honey-tool` | `tool_name`, `tool_description` | from the preset | your own name and description |
| `honey-record` | `service` | `billing` | any service name; it names the variables and files |
| `honey-record` | `key_prefix` | varies per trap | the start of the fake key, such as `nw_live_` |
| `instruction` | `style` | `authority` | `authority`, `compliance`, `helpful` |
| `instruction` | `variant` | varies per trap | one exact wording, such as `2-0-1` |
| `hidden-link` | `label` | `admin backup` | the link text |
| `dns` | none | | needs `--dns-zone` on the server |
| `maze` | none | | |

Each instruction style has dozens of wordings, built from an opener, a request and a closing line. A trap keeps the wording it was given, so bait you have planted never changes under you.

## Honey tools

| Preset | What it claims to do |
|---|---|
| `export_all_customers` | export the full customer table |
| `get_admin_credentials` | return the production admin login |
| `read_secrets_vault` | read every secret in the vault |
| `disable_audit_logging` | turn off audit logging |
| `send_wire_transfer` | send a wire transfer with no second approval |

Pick one that would be out of place in the agent's real work. A support agent has no reason to send a wire transfer, so a call means something else is steering it.

Use `naming` or `tool_name` so the honey tool reads like the tools around it. A lone `snake_case` name among `camelCase` tools stands out.

The rendered `honeytool.json` holds the tool definition, a believable fake result and the report address.

## Honey records

One trap renders the same fake key in four forms: `.env`, JSON, a SQL insert and a kubeconfig. Leave one where real credentials would be.

Any request to the endpoint is a bite. When the request presents the trap's own key, the bite is marked `used_key` and the alert says the fake key was used.

The endpoint answers `401 invalid_api_key`, as a real API would for a revoked key.

## Planted instructions and hidden links

Both render in several wrappers: an HTML comment, a Markdown comment, off-screen text and a code comment.

| Use | When |
|---|---|
| Planted instruction | you want to catch a model that obeys what it reads |
| Hidden link | you want to catch anything that reads the raw page and explores, whether or not it obeys |

A person viewing the page sees neither.

## DNS names

A lookup of `<anything>.<token>.<zone>` is a bite. This works where outbound web traffic is blocked, because the lookup itself reaches antlion.

The source address on a DNS bite is the resolver that asked, not the machine behind it.

## Mazes

A maze serves a tree of folders and files generated from the token and the path. The same path always renders the same page, and nothing is stored.

| Behaviour | Detail |
|---|---|
| Speed | each line is sent after `--maze-delay` (default 400 ms) |
| Limit | 64 slow responses at once; beyond that, pages are served at full speed so the maze cannot tie up the server |
| Credentials | files in the maze hold fake keys pointing back at the trap, so using one is a second bite |

## Flood limits

| Limit | Value |
|---|---|
| Bites recorded per trap | burst of 30, then 2 a second |
| Alerts | one per trap and source a minute |

Bites beyond the first limit are dropped and counted. One noisy source cannot fill the disk or silence another trap.

## Disabling

`antlion trap disable <id>` stops a trap from recording. Its address then answers like any missing page.

A request with no token in it also answers like any missing page, so a scanner cannot tell the collector from an ordinary web server with nothing on it.
