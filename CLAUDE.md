# synology-mcp

MCP server in Go for a Synology NAS (DSM). It runs as a container on that same NAS, reachable only from the home network. `unifi-mcp` is its sister project; the two share a structure but no code.

## Commands

- Test: `go test ./...`
- Same checks as CI: `gofmt -l .`, `go mod tidy -diff`, `go vet ./...`, `go run ./tools/privacycheck`
- Run: `go run ./cmd/synology-mcp` (needs `secrets/mcp_token`)
- Enable the commit hook once per clone: `git config core.hooksPath .githooks`

## Layout

- `cmd/synology-mcp`: startup, shutdown and the container health check
- `internal/config`: environment settings and credential files. `upstream.go` lists what Synology needs.
- `internal/server`: token check and MCP tools
- `tools/privacycheck`: finds real network details in files or history

## Rules

**Private data.** The repository is meant to become public, including its history.
- Never commit anything taken from a real system: names, serial numbers, MAC or IP addresses, hostnames, usernames, captured responses. Captures go in `/captures`, which git ignores.
- Write test data by hand. Use 192.0.2.x, 198.51.100.x, 203.0.113.x, MACs starting 00:00:5e:00:53 and example.com.
- Do not weaken `privacycheck` or skip the hook to get a commit through.

**Credentials.** The user enters them with `scripts/setup-secrets.ps1`.
- Never open, print or ask for the contents of `secrets/`.
- Keep credentials in `config.Secret`, and call `Reveal` only where the value is sent.
- Never put them in URLs, logs, errors or tool results. Filter them out of upstream responses too.

**Changes to the NAS.** The server is read-only by default (`ALLOW_WRITES=false`).
- Enforce read-only vs write separation in `internal/dsm` client code (`Call` refuses writes; `PlanWrite`/`ApplyWrite` require `ALLOW_WRITES=true` and an exact write allowlist entry). Tool annotations are only hints.
- Tools that change things are off by default and run in two steps: `plan_write` returns the exact request and a single-use expiring `plan_id`, and `apply_write` executes that ID after the user approves.
- Before enabling writes on a real NAS, the user needs a current DSM configuration backup and a data backup stored elsewhere. Stopping `ContainerManager` or restarting the NAS also stops this server.

## Design

A few general tools instead of hundreds:
1. search the endpoint catalogue
2. describe one endpoint
3. call a read endpoint, with limits on response size and paging
4. a few shortcuts for frequent questions

## DSM API notes

Starting points from general knowledge. Confirm each against the real NAS before relying on it.
- Calls go to `/webapi/entry.cgi` with `api`, `version` and `method`. `SYNO.API.Info` with method `query` and `query=all` lists every API on the NAS with its versions. It does not list methods or parameters, so the catalogue needs those from Synology's published guides or by observing DSM.
- Sign in with `SYNO.API.Auth`. Send the password in a POST body, never in the URL. Session IDs are credentials too. Reuse the session, renew it when it expires, and sign out on shutdown. Stop after a failed sign-in: repeated attempts can trigger DSM's auto-block.
- With 2FA, the first sign-in needs a code from the user, and DSM can then issue a device token for later ones. Treat that token as a credential.
- The HTTP method says nothing about whether a call changes data. Allow reads by exact `api` and `method`, and refuse everything else. A name such as `get` or `list` is a hint, not proof.
- Start with an account without admin rights, and note which calls need more.
- DSM often has a self-signed certificate. Trust it through `upstream_ca.pem`; never turn verification off.
