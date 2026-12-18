# Security Policy

## Supported Versions

Only the latest release on `main` and the corresponding `ghcr.io/patrickdomnick/synology-mcp` container image are actively maintained and patched.

| Version | Supported |
| :--- | :--- |
| Latest release on `main` (`ghcr.io/patrickdomnick/synology-mcp:latest`) | ✅ Yes |
| Older releases / tags | ❌ No |

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues or pull requests.**

If you discover a security vulnerability in `synology-mcp`, please report it privately via GitHub Private Vulnerability Reporting:

- **Private Advisory Form**: https://github.com/patrickdomnick/synology-mcp/security/advisories/new

Please include reproduction steps, affected files or endpoints, and potential impact. `synology-mcp` is maintained on a best-effort basis; you can expect an initial acknowledgment within **7 days** and coordinated disclosure once a fix is verified and released.

## Security Architecture Overview

- **Local-Network Scope & Bearer Auth**: Intended for deployment on a trusted local network (never exposed directly to the public internet). All MCP requests require a bearer token (`mcp_token`, minimum 32 characters); only `/healthz` is unauthenticated and returns liveness status only.
- **Read-Only by Default (`ALLOW_WRITES=false`)**: Read-only vs. write enforcement lives in `internal/dsm` (`Call` refuses writes; `PlanWrite` / `ApplyWrite` require `ALLOW_WRITES=true` and an exact write allowlist entry). Opt-in writes use a two-step `plan_write` → `apply_write` flow with single-use, 5-minute expiring plan IDs.
- **Credential & TLS Protection**: Credentials are loaded from secret files wrapped in `config.Secret` and redacted from logs, errors, and upstream responses. DSM login credentials are sent in the HTTP POST body (never in URLs), and self-signed DSM certificates are trusted explicitly via `upstream_ca.pem` without disabling TLS verification.
- **Container & Supply-Chain Hardening**:
  - Container image runs as non-root with a read-only root filesystem and `--cap-drop ALL`.
  - All GitHub Actions are pinned to immutable commit SHAs under a `selected` actions allowlist with least-privilege permissions and `persist-credentials: false`.
  - Automated security checks include CodeQL (`go` and `actions`), `gosec`, `govulncheck`, `gitleaks`, custom `privacycheck` (files + git history), Trivy `CRITICAL`/`HIGH` container scanning, SBOM generation, SLSA build provenance attestations, and a 7-day Dependabot supply-chain cooldown.
