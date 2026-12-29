# synology-mcp

A small [MCP](https://modelcontextprotocol.io) server for a Synology NAS. It aims to reach everything the DSM web API offers through a few general tools, instead of one hand-written tool per feature.

**Status:** deployed and verified on a Synology NAS. Read-only by default (`ALLOW_WRITES=false`), with opt-in two-step write support (`ALLOW_WRITES=true`) via `plan_write` and `apply_write`.

## Tools

General tools:
- `server_status` — Server version, read-only mode, catalogue size, and configuration status.
- `search_endpoints` — Search the read-only DSM endpoint catalogue (and optionally uncatalogued NAS APIs from `SYNO.API.Info`).
- `describe_endpoint` — Inspect parameters, paging support, admin requirements, and live NAS availability for an endpoint.
- `call_endpoint` — Call an allowlisted read-only DSM endpoint with optional paging and response size limits (`max_bytes`).

Shortcuts:
- `nas_overview` — Hardware, DSM version, uptime, temperature, CPU/memory utilization, and health status. Load averages (`load_1m`, `load_5m`, `load_15m`) are real Linux load averages: DSM reports them ×100, and the tool divides by 100. `cores` is the physical core count DSM reports (SMT CPUs run twice as many threads), and `load_per_core_1m` is `load_1m / cores`.
- `storage_summary` — Storage pools, volumes, capacity usage, and disk SMART/temperature status.
- `list_packages` — Installed DSM packages, filterable by status or query.
- `list_containers` — Container Manager (Docker) containers and Compose projects.

Synology Photos (Shared Space only; a personal library is visible to its owner alone):
- `search_photos` — Find photos by keyword (place, person, folder, file name), day range or folder.
- `list_photo_folders` — Browse the folders.
- `view_photo` — Look at one photo as a preview image.
- `analyze_photos` — Look through the whole library: duplicates and the folders they are in, dates in the future, tiny and huge files.
- `list_photo_albums`, `list_photo_people` — Albums of this account, and people recognised by face.

With `ALLOW_WRITES=true` these stage a change; `apply_write` carries it out after approval:
- `plan_photo_change` — Set or shift dates, rate, describe, tag, move or delete photos, chosen by ID, word, date or folder.
- `plan_remove_duplicates` — Delete extra copies. One always stays, and a copy only goes if its checksum equals that of the one that stays.
- `plan_photo_reorganize`, `plan_remove_empty_folders` — Move many folders to a new structure at once, then remove the old ones that are empty. Nothing is overwritten.
- `plan_photo_album`, `plan_photo_folder`, `plan_photo_people` — Albums (including sharing with one DSM user), folders, and names of people.
- `plan_file_move` — Move or rename up to 50 files inside the folders that `FILE_FOLDERS` names. Nothing is overwritten or deleted. Without that setting the tool does not exist.
- `photo_job` — Progress of a long change, or stop it. One runs at a time.

Deleted photos go to the recycle bin of the shared folder `photo`. If the first one doesn't arrive there, the job stops. The account needs access to that shared folder in File Station.

Write tools (only registered when `ALLOW_WRITES=true`):
- `plan_write` — Validate and stage an allowlisted DSM write operation without executing it; returns a single-use `plan_id`, parameter preview, and risk note for user approval.
- `apply_write` — Execute a staged `plan_id` once after user approval (plans expire after 5 minutes).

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
| `ALLOW_WRITES` | environment | Enable two-step write tools (`plan_write` / `apply_write`). Default `false`. |
| `FILE_FOLDERS` | environment | Folders in which `plan_file_move` may move files, such as `/homes/ada/Documents`, separated by `;`. Default: none. |
| `mcp_token` | secrets folder | Token that MCP clients must send. At least 32 characters. |
| `synology_username` | secrets folder | DSM account made just for this server. |
| `synology_password` | secrets folder | Password of that account. |
| `upstream_ca.pem` | secrets folder | Optional. Certificate to trust if DSM uses a self-signed one. |
| `webhook_<name>` | secrets folder | Optional. An `https` webhook URL for DSM notifications, see below. |

## Notification webhooks

With writes enabled, the server can manage the webhooks under Control Panel > Notification > Webhooks, for example to post alerts to a Discord channel. A webhook URL works like a password, so the MCP client never sends or sees it:

1. Save the URL in a file named `webhook_<name>` in the secrets folder ([how](docs/deploy.md#add-a-webhook-url)). No restart is needed.
2. Call `SYNO.Core.Notification.Advance.FilterSettings.Template` `list` to get the `template_id` of the rule (All, Warning or Critical).
3. Plan and apply `SYNO.Core.Notification.Push.Webhook.Provider` `create`, naming the file instead of the URL:

```json
{
  "provider": "Discord",
  "template_id": 2,
  "url": "secret:webhook_discord",
  "req_param": "{\"content\": \"@@TEXT@@\"}"
}
```

`list`, `set`, `delete` and `send_test` work on the same API. A reference can only name a `webhook_*` file, is only accepted as the URL of a webhook, and is resolved when the plan is applied. Only custom webhooks that use POST can be created. Synology does not document this API; the parameters follow DSM 7.4's own web interface.

## Security

- Every MCP request needs the token. Only `/healthz` is open, and it reveals nothing.
- Read-only by default; writes require `ALLOW_WRITES=true`, an exact write allowlist entry, and two-step `plan_write` → `apply_write` approval.
- Responses hide credentials, including in `apply_write` results and `plan_write` previews: credential fields, the server's own secrets, every value of container environment variables (`Config.Env` and compose `environment:` blocks keep only the names; `${VAR}` references stay), passwords in URLs, webhook tokens, token query parameters and `NAME_TOKEN=value` style assignments. Hidden values read `[redacted]`. `plan_write` refuses parameters that contain `[redacted]`, so a redacted `compose.yaml` cannot be written back over the real one.
- Notification webhooks show only fields known to be harmless. URLs, header values and body text are hidden.
- Do not expose it to the internet.
- `tools/privacycheck` and gitleaks run before each commit and in CI, to keep credentials and details of real networks out of the repository.
