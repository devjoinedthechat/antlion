# Security

antlion is a server that strangers are meant to reach. A way to learn which addresses are traps, to silence one, or to get from the collector to anything else is a vulnerability.

## Reporting

Report privately through GitHub: the repository's **Security** tab, then **Report a vulnerability**. Please do not open a public issue.

Include the version (`antlion version`), how the server was started, and the requests that show the problem.

## In scope

- Telling the collector from an ordinary web server, or a trap from a real address, without touching a token.
- Working a trap's token back from its bait, such as from a canary phrase or a fake key.
- Stopping a bite from being recorded or alerted, other than by the documented flood limits.
- Reaching the management API or dashboard without the key, or from the collector's listener.
- Making the server send a request somewhere it should not, through a sink address or a redirect.
- Forging or replaying a signed webhook.
- Content from a bite running as script or markup in the dashboard.
- A lab run reading a real file or reaching a real host.

## Out of scope

- A visitor who finds bait and simply does not touch it.
- The client label on a bite, which is a header the client chose.
- Anyone holding the management key.
- A deployment that exposes the management listener to the internet against [docs/deploy.md](docs/deploy.md).
