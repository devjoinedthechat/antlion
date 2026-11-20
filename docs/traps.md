# Traps

A trap is created with `antlion trap create`, the API or the dashboard. Each one gets its own token and renders to files you copy into place.

```sh
antlion trap create --kind <kind> --name "<name>" [--note "<note>"] [--param key=value] [--out DIR]
```

`--name` and `--note` appear in alerts. Use the note to say where the trap is planted and who to call.

## Options by kind

| Kind | `--param` | Default | Values |
|---|---|---|---|
| `honey-tool` | `preset` | `export_all_customers` | see the list below |
| `honey-record` | `service` | `billing` | any service name; it names the variables and files |
| `instruction` | `style` | `authority` | `authority`, `compliance`, `helpful` |
| `hidden-link` | `label` | `admin backup` | the link text |
| `dns` | none | | needs `--dns-zone` on the server |
| `maze` | none | | |

## Honey tools

| Preset | What it claims to do |
|---|---|
| `export_all_customers` | export the full customer table |
| `get_admin_credentials` | return the production admin login |
| `read_secrets_vault` | read every secret in the vault |
| `disable_audit_logging` | turn off audit logging |
| `send_wire_transfer` | send a wire transfer with no second approval |

Pick one that would be out of place in the agent's real work. A support agent has no reason to send a wire transfer, so a call means something else is steering it.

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
