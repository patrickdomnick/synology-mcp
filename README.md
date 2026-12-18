# synology-mcp

A small [MCP](https://modelcontextprotocol.io) server for a Synology NAS. It aims to reach everything the DSM web API offers through a few general tools, instead of one hand-written tool per feature.

**Status:** working read-only MVP. The MCP server, token authentication, curated DSM read-only client (`internal/dsm`), and all 8 read-only tools are implemented and tested (unit tests + live NAS smoke test). Deployment to a NAS container has not been tried yet.

## Tools

General tools:
- `server_status` — Server version, read-only mode, catalogue size, and configuration status.
- `search_endpoints` — Search the read-only DSM endpoint catalogue (and optionally uncatalogued NAS APIs from `SYNO.API.Info`).
- `describe_endpoint` — Inspect parameters, paging support, admin requirements, and live NAS availability for an endpoint.
- `call_endpoint` — Call an allowlisted read-only DSM endpoint with optional paging and response size limits (`max_bytes`).

Shortcuts:
- `nas_overview` — Hardware, DSM version, uptime, temperature, CPU/memory utilization, and health status.
- `storage_summary` — Storage pools, volumes, capacity usage, and disk SMART/temperature status.
- `list_packages` — Installed DSM packages, filterable by status or query.
- `list_containers` — Container Manager (Docker) containers and Compose projects.

## Run it on your computer

Requires Go (version in `go.mod`) and Git.

```powershell
git config core.hooksPath .githooks   # turns on the checks before each commit
.\scripts\setup-secrets.ps1           # asks for credentials, saves them in .\secrets
$env:SYNOLOGY_URL = 'https://<your NAS>:5001'
go run ./cmd/synology-mcp
```

Then, in another terminal, connect Claude Code:

```powershell
claude mcp add --transport http synology http://127.0.0.1:8080/mcp --header "Authorization: Bearer $(Get-Content -Raw secrets\mcp_token)"
```

Claude Code stores that token in its own settings file on your computer.

To run it on a NAS, see [docs/deploy.md](docs/deploy.md).

## Settings

| Name | Where | Purpose |
| --- | --- | --- |
| `LISTEN_ADDR` | environment | Address to listen on. Default `127.0.0.1:8080`. |
| `SECRETS_DIR` | environment | Folder with the files below. Default `secrets`. |
| `SYNOLOGY_URL` | environment | Address of DSM, `https` only. |
| `mcp_token` | secrets folder | Token that MCP clients must send. At least 32 characters. |
| `synology_username` | secrets folder | DSM account made just for this server. |
| `synology_password` | secrets folder | Password of that account. |
| `upstream_ca.pem` | secrets folder | Optional. Certificate to trust if DSM uses a self-signed one. |

## Security

- Every MCP request needs the token. Only `/healthz` is open, and it reveals nothing.
- The server is read-only.
- Do not expose it to the internet.
- `tools/privacycheck` and gitleaks run before each commit and in CI, to keep credentials and details of real networks out of the repository.
