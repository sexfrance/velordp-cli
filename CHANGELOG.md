# Changelog

All notable changes to velordp-cli. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow [Semantic Versioning](https://semver.org/).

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
