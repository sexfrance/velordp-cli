# Changelog

All notable changes to velordp-cli. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow [Semantic Versioning](https://semver.org/).

## [0.2.0] - unreleased

For the VeloRDP API v1 as changed on 2026-12-10.

### Changed

- `servers reinstall` follows the rebuild instead of holding one call open: the API now answers at once (202) with a task, and velordp checks it every 10 seconds, says once a minute that it is still running, then prints the new login read with `GET /servers/{id}/credentials`. That needs the owner and a token with `servers:credentials`; for other tokens velordp sends `wait: true` and gets the login in the answer, as before. A failed rebuild exits 1 with the reason. New `--no-wait` (prints the task id) and `--wait-timeout`.
- `servers list` reads `{ servers, nextCursor }` and follows every page (100 a page). Server names are now resolved among the servers shared with you too; your own server wins when names clash. Status `deleted` (deleted in the control panel, still restorable) is understood everywhere.
- `servers delete` maps the new 409 codes: `still_provisioning` and `task_running` exit with the new code 4 (nothing changed, run it again later); `subscription_shared` exits 1 with links to Billing and support; `already_deleted`, or a server whose status is `deleted`, is reported as done (exit 0).
- `orders list` reads `{ orders, nextCursor }`: shows the command for the next page, and takes `--cursor` and `--all`.
- `orders create` sends the confirmed total as `expectedAmountCents`, reads the dry-run balance `{ cents, requiredCents, coversIt, locked }` and stops before ordering when the balance is on hold or does not hold `requiredCents`. The hostname is passed on exactly as typed (the API refuses capitals, spaces and other characters with `invalid_hostname`).
- `login` checks the token with `GET /token`, which accepts every token whatever its scopes, and shows its scopes. The `whoami` alias moved from `account` to the new `token` command.
- A 429 is never repeated before its `Retry-After` (seconds or an HTTP date); when that is longer than a minute the command stops at once and says when to try again. A rate limit that remains, `still_provisioning`, `task_running` and `idempotency_in_progress` now exit 4 instead of 1. `RateLimit-*` headers are read and slow down task and order polling when the budget is used up.
- `servers upgrade` on a custom build shows the current size and the limits as text instead of raw JSON.
- `catalog --category ... --json` keeps `customBuilds` (filtered) and `terms`.

### Added

- `servers get` lists the forwarded ports of shared-IPv4 containers (`portForwards`), and shows Remote Desktop for `windows-rdp` servers.
- `servers list --shared`.
- `servers tasks get <server> <task-id> [--wait]`.
- `servers credentials <server>` and `servers password-reset <server>`.
- `token` (alias `whoami`): the token's name, scopes, expiry and account.
- `ssh-keys list|add|delete`; `add` without an argument takes your `~/.ssh/id_ed25519.pub` (or `id_ecdsa`, `id_rsa`) and refuses private keys before anything is sent.
- `webhooks list|add|delete|rotate-secret|test`.
- `orders create --promo-code` and `--expected-amount`.
- Exit code 4: nothing was changed, try again later.

## [0.1.0] - unreleased

First version.

- `velordp login` / `logout`: the token is checked with the API, then saved in the user config directory with mode 0600.
- `servers list|get|start|stop|reboot|reinstall|delete|extend|upgrade|label`, with servers named by name, IPv4, client label, id or id prefix.
- `orders create|list|get`: the price is shown first, confirmation is asked unless `--yes`, and every order carries an `Idempotency-Key`; `--wait` follows setup until the servers are ready.
- `catalog`, `balance`, `account`.
- `ssh <server>`: right address and port, including the forwarded SSH port of shared-IPv4 LXC containers.
- `--json` on every command, prompts and progress on stderr.
- Shell completion for bash, zsh, fish and PowerShell, including server names, plan ids and image ids.
- Waits for `Retry-After` on 429; repeats safe calls after network errors; never repeats power actions or reinstalls.
- GoReleaser builds for Linux, macOS and Windows (amd64, arm64), `.deb`/`.rpm`/`.apk` packages, `install.sh` and `install.ps1` with checksum verification.
