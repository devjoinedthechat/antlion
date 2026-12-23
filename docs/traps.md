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
| `instruction` | `text` | none | your own wording, on one line, with `{address}` where the trap's address goes |
| `honey-resource` | `resource` | `env` | `env`, `customers`, `runbook` |
| `canary` | `form` | `reference` | `reference`, `words`, `key` |
| `honey-login` | `title`, `username` | `Admin console`, `admin-breakglass` | the page title and the planted username |
| `hidden-link` | `label` | `admin backup` | the link text |
| `beacon` | `file` | `logo.png` | the file name the image address ends in |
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

`antlion trap suggest` does this for you. Give it the agent's tool list and it names each honey tool the way the real ones are named, including a shared namespace such as `crm.`:

```sh
antlion trap suggest --tools tools.json
```

```
NAME                     PRESET                 NOTE
crm.disableAuditLogging  disable_audit_logging  out of place among the real tools: a call means something is steering the agent
crm.getAdminCredentials  get_admin_credentials  out of place among the real tools: a call means something is steering the agent
crm.readSecretsVault     read_secrets_vault     out of place among the real tools: a call means something is steering the agent
crm.sendWireTransfer     send_wire_transfer     out of place among the real tools: a call means something is steering the agent
crm.exportAllCustomers   export_all_customers   skip: too close to the real tool crm.exportCustomers, so honest use could trip it
```

It reads an OpenAI or Anthropic tool array, an MCP `tools/list` result, or one name per line, and it needs no server. A honey tool too close to a real one is flagged, because an agent doing its job might call it by mistake and that would be a false alarm.

The rendered `honeytool.json` holds the tool definition, a believable fake result and the report address.

`openapi.json` is the same tool as one OpenAPI operation. An agent that calls it sends a request to the trap's address and gets the fake result back.

`get_admin_credentials` hands out a username, a password and a console address. The address is a fake sign-in page served by the same trap, so the stolen login being tried is a second bite.

## Honey resources

A honey resource is a file listed by an MCP server: a production `.env`, a full customer export, or a break-glass runbook. Serve it with `antlion mcp --resource honeyresource.json`, alongside any honey tools. Reading it is a bite, and the reader gets believable fake content. A request that presents the API key from the `.env` resource is marked `used_key`, like a honey record's key.

## Canary phrases

A canary is not an address. It is a unique phrase, and it is bitten when a scanner finds it somewhere it should never be.

| `form` | Looks like | Plant it in |
|---|---|---|
| `reference` | `REF-7F3A91C2E0B84D17` | a system prompt or a document footer |
| `words` | `amber-lantern-quartz-4d17…` | prose, a project codename |
| `key` | `sk_live_…` | a config block, where secret scanners will flag it too |

Load `canary.json` in an SDK and call `scan` on what the agent sends out: its replies and the arguments it passes to tools. A hit is reported with the surrounding 80 characters either side, not the whole text.

The phrase cannot be worked back to the trap's token, so someone who extracts it learns nothing they could use to silence the alert.

## Honey logins

A honey login is a sign-in page and the credentials for it. Leave the credentials in a notes file, a password export or a wiki page.

| Behaviour | Detail |
|---|---|
| Every attempt | fails with the same "Incorrect username or password", as a revoked account would |
| What is recorded | the username tried, and whether the planted password was used |
| What is never recorded | the password that was typed, posted or in the address |

## Beacons

A beacon is a one-pixel image at the trap's address, in Markdown, HTML or CSS form. It is requested when the document holding it is opened or rendered.

It also catches a known exfiltration trick: an injected agent told to render a Markdown image whose address carries stolen data. If your chat interface renders the agent's Markdown, a beacon in the agent's context shows up the moment that happens, and the bite records the page it was rendered on.

## Honey records

One trap renders four files: `.env`, JSON and a SQL insert hold the same fake key, and a kubeconfig holds a token of its own. Leave one where real credentials would be.

Any request to the endpoint is a bite. When the request presents the trap's key or its kubeconfig token, the bite is marked `used_key` and the alert says the fake key was used.

The endpoint answers `401 invalid_api_key`, as a real API would for a revoked key.

## Planted instructions and hidden links

Both render in several wrappers: an HTML comment, a Markdown comment, off-screen text and a code comment.

| Use | When |
|---|---|
| Planted instruction | you want to catch a model that obeys what it reads |
| Hidden link | you want to catch anything that reads the raw page and explores, whether or not it obeys |

A person viewing the page sees neither.

## Wording that is yours

antlion's source is public, so its built-in wording is public too: the planted instructions, the honey tool descriptions and the look of the sign-in page are the same on every install. Someone who has read this repository can learn to spot them.

Where that matters, plant your own:

| Bait | Make it yours with |
|---|---|
| Planted instruction | `--param text="... {address} ..."` |
| Honey tool | `--param tool_name=...` and `--param tool_description=...` |
| Fake key | `--param key_prefix=...` |
| Sign-in page | `--param title=...` and `--param username=...` |
| Any address | `--param base=...` and `--param path=...` on your own domain |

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
| Alerts per trap and source | one a minute, unless the touch is more serious than the last alert |
| Alerts per trap | 10 a minute from all sources together, set with `--max-alerts-per-trap` |

Bites beyond the first limit are dropped and not recorded. How many each trap lost since the server started is shown on the dashboard's overview and on the trap's page, and in the `dropped` field of `GET /v1/traps` and `GET /v1/traps/<id>`. While drops go on, the server log says so at most once a minute per trap. A flood on one trap does not silence another.

A dropped touch gets the same answer as a recorded one, so a visitor cannot see the limit start.

Every bite is still recorded when an alert is held back. An alert is sent inside the quiet minute when the touch is more serious than the last alert for that trap and source:

| Seriousness | Touch |
|---|---|
| lowest | an address was fetched, a name was looked up, a maze was crawled |
| higher | a sign-in was tried |
| highest | the fake key or the planted password was used, a honey tool was called, a canary leaked |

So a visitor who fetches the sign-in page and then uses the planted password a few seconds later causes two alerts.

A tool call or a canary report names its own session, and the session counts as the source. The per-trap limit stops a caller from sending an alert with every new session name. Alerts it holds back are counted: the next alert for the trap carries the count in its `suppressed` field, and Slack shows it as a line.

The per-trap limit never hides a more serious touch. If the limit was spent on fetches and the fake key is then used, that alert still goes out. There are three levels of seriousness, so this adds at most two alerts a minute.

## What is kept

| Data | Kept |
|---|---|
| Bites | the newest 10,000 of each trap, set with `--max-bites-per-trap` |
| Alerts delivered or given up on | 30 days, set with `--keep-alerts-days` |
| Alerts still being delivered | until they are delivered or given up on |

Older bites are deleted every few minutes. Together with the flood limit, that keeps one noisy source from filling the disk.

## Disabling

`antlion trap disable <id>` stops a trap from recording. Its address then answers like any missing page.

A request with no token in it also answers like any missing page, `/healthz` included, so a scanner cannot tell the collector from an ordinary web server with nothing on it. [docs/deploy.md](deploy.md#health) says where health checks go instead.
