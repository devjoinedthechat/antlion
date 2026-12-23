# Deploying antlion

antlion is one binary and one SQLite file.

```sh
antlion serve \
  --db /var/lib/antlion/antlion.db \
  --collector :8080 \
  --manage 127.0.0.1:8081 \
  --public-url https://c.example.com
```

Most flags can also be set through an environment variable: `ANTLION_DB`, `ANTLION_COLLECTOR`, `ANTLION_MANAGE`, `ANTLION_PUBLIC_URL`, `ANTLION_DNS`, `ANTLION_DNS_ZONE`, `ANTLION_DNS_A`, `ANTLION_DNS_AAAA`, `ANTLION_DNS_NS`, `ANTLION_TRUSTED_PROXIES`, `ANTLION_MAX_BITES_PER_TRAP`, `ANTLION_KEEP_ALERTS_DAYS`, `ANTLION_MAX_ALERTS_PER_TRAP`, `ANTLION_COLLECTOR_HEALTH_PATH`, and `ANTLION_BLOCK_PRIVATE_SINKS=1`.

## Two listeners

| Listener | Serves | Who should reach it |
|---|---|---|
| `--collector` | bait addresses only | anything that might touch a trap |
| `--manage` | the API under `/v1` and the dashboard | your team |

The management listener binds to localhost by default. Reach it over a VPN or an authenticated proxy. Do not put it on the same public host name as the collector.

## TLS

antlion serves plain HTTP. Put a TLS-terminating proxy in front of the collector and set `--public-url` to the `https://` address, because that URL is written into every trap.

Changing `--public-url` later changes what new renders say. Traps already planted keep pointing at the old address.

Have the proxy send `X-Forwarded-Proto`. A maze writes links back to itself and uses that header to choose `https`.

## Your own host names

Any host name that reaches the collector works as a bait address, because a trap is recognised by its token and not by the host. Point `files.yourcompany.com` at the collector, then create traps with `--param base=https://files.yourcompany.com`.

## Behind a proxy

By default the source of a bite is the peer address. Behind a proxy that would be the proxy.

```sh
antlion serve --trusted-proxies 10.0.0.0/8,192.168.0.0/16 ...
```

`X-Forwarded-For` is then read from the nearest hop outwards and stops at the first address that is not one of your proxies. Entries a client wrote itself are not believed.

## DNS collector

1. Pick a zone you control, such as `t.example.com`.
2. At your DNS provider, delegate it to the antlion server:

   ```
   t.example.com.      NS   ns-antlion.example.com.
   ns-antlion.example.com.  A    203.0.113.10
   ```

3. Start antlion with the DNS collector:

   ```sh
   antlion serve --dns :53 --dns-zone t.example.com --dns-a 203.0.113.10 --dns-ns ns-antlion.example.com ...
   ```

`--dns-a` is the address returned for trap names. Point it at the collector so that a web request following the lookup is recorded too.

`--dns-zone` takes several zones, comma-separated. The first is the default; a trap picks another with `--param zone=`.

Port 53 needs root or the `CAP_NET_BIND_SERVICE` capability on Linux.

## Alert destinations

Set `--block-private-sinks` when people you don't fully trust can add destinations. antlion then sends alerts only to public addresses. It refuses:

| Addresses | Examples |
|---|---|
| loopback, private and link-local | `127.0.0.1`, `10.0.0.0/8`, `169.254.169.254`, `fd00::/8`, `fe80::/10` |
| shared and reserved IPv4 | `0.0.0.0/8`, `100.64.0.0/10`, `198.18.0.0/15`, `240.0.0.0/4` |
| multicast | `224.0.0.0/4`, `ff00::/8` |
| IPv6 that carries one of the above | `::ffff:10.0.0.1`, NAT64 `64:ff9b::a00:1`, 6to4 `2002:a00:1::` |

The check runs on the address antlion connects to, after the host name is resolved, so a public name that points at a private address is refused too. Redirects are never followed.

An alert never carries the trap's token, in any form: where a path, host name, query or body held it, the alert shows `[token]`. The dashboard and the API keep the full record.

## The API key

The key is printed once, on the first start with an empty database, when the server runs in a terminal. Under a service manager stderr goes to a log, so the key is not printed there: run `antlion key rotate` once to get one. Only its SHA-256 hash is stored.

The dashboard session cookie is signed with a key kept in the database, so sessions survive a restart. Sessions last seven days.

To replace the key, for example when it may have leaked:

```sh
antlion key rotate --db /var/lib/antlion/antlion.db
```

It prints the new key once. The old key stops working at once, and every dashboard session signed in with it ends. It works on the database file, so the server can keep running.

## What is kept

| Data | Kept | Flag |
|---|---|---|
| Bites | the newest 10,000 of each trap | `--max-bites-per-trap`, 0 keeps all |
| Alerts delivered or given up on | 30 days | `--keep-alerts-days`, 0 keeps all |
| Alerts still being delivered | until delivered or given up on | |

The server deletes what is past these limits when it starts and every five minutes after. It deletes in small batches, so bites arriving meanwhile are recorded as usual.

The flood limit's counts of dropped touches are kept in memory and start again from zero after a restart.

## Backups

Copy the database with SQLite's online backup, not `cp`, while the server runs:

```sh
sqlite3 /var/lib/antlion/antlion.db ".backup '/backups/antlion.db'"
```

## Health

`GET /healthz` on the management listener answers `ok` when the database answers, and `503` when it does not. It needs no key.

The collector has no health path by default: `/healthz` there answers like any missing page, so a visitor cannot tell the collector from an empty web server. If a load balancer in front of the collector must check it, choose a path of your own:

```sh
antlion serve --collector-health-path /lb-check-7f2 ...
```

That path then answers `ok`. Anyone who learns it can tell the server apart, so pick one that is not easy to guess.
