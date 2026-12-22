# Run on a Synology NAS

Needs Container Manager and an `amd64` (x86-64) or `arm64` NAS.

1. **Publish an image.** Pushing to `main` (or pushing a `vX.Y.Z` tag) automatically runs CI, bumps the SemVer version starting at `1.0.0`, creates a GitHub release, and builds `ghcr.io/patrickdomnick/synology-mcp:<version>` (`linux/amd64` and `linux/arm64`).
2. **Let the NAS download it.** While the package is private, the NAS must sign in to `ghcr.io` with a GitHub token that can only read packages. If the GHCR package is public, Container Manager pulls it directly.
3. **Create the project folder** on the NAS, for example `/docker/synology-mcp`, with `compose.yaml` and a `.env` based on `.env.example`. Set `VERSION` to the exact version (and optionally `ALLOW_WRITES=true` only after taking a DSM backup and locking down network access).
4. **Add the credentials.** Copy your local `secrets` folder into the project folder. Make it readable only by the user whose IDs are in `PUID` and `PGID`. Avoid shared folders that other people can open.
5. **Start it** in Container Manager as a project. The container should become healthy.
6. **Add HTTPS.** In DSM's reverse proxy settings, forward an HTTPS hostname to `http://localhost:8082`. The container itself is not reachable from the network.
7. **Limit who can connect.** Use a reverse proxy access control profile, the DSM firewall, or both, so that only your chosen computers are allowed. The container must still be able to reach DSM on the same NAS, so allow the Docker network in the firewall.
8. **Connect Claude Code** with `https://<hostname>/mcp` and the token. Your computer must trust the certificate; for a private certificate authority, set `NODE_EXTRA_CA_CERTS`.

Do not forward a port to this service on your router.

**Update:** change `VERSION` and recreate the project. **Roll back:** set the old version again.

**Replace the MCP token:** delete `secrets/mcp_token`, run the setup script, copy the new file to the NAS, restart the container and update the clients.

## Add a webhook URL

For [notification webhooks](../README.md#notification-webhooks), save the URL as a file in the project's `secrets` folder. The name must be `webhook_` followed by lowercase letters, digits, `_` or `-`, without a file extension. In PowerShell, this asks for the URL without showing it:

```powershell
$url = [Net.NetworkCredential]::new('', (Read-Host 'Webhook URL' -AsSecureString)).Password
[IO.File]::WriteAllText('\\<your NAS>\docker\synology-mcp\secrets\webhook_discord', $url)
```

The user in `PUID` must be able to read the file. It is read each time a plan is applied, so no restart is needed. DSM stores its own copy: after replacing the file, apply `set` to the webhook too.
