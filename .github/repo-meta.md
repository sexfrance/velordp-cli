# Repository metadata

What to set on GitHub for `sexfrance/velordp-cli` (Settings, the "About" box). Kept here so it is reviewed like code and can be applied with one command.

## Description (327 of 350 characters)

```text
VeloRDP CLI: manage Linux VPS, LXC containers and VDS servers in Amsterdam from the terminal. List, start, stop, reboot, reinstall, extend and upgrade servers, order new ones with price-first confirmation and idempotency keys, SSH in with the right port, --json for scripts. One static Go binary for Linux, macOS, Windows. MIT.
```

## Website

```text
https://velordp.cloud/docs/api
```

## Topics (19 of 20)

```text
velordp cli command-line golang vps lxc kvm vds linux-server cloud-cli devops sysadmin ssh rest-api-client infrastructure automation reseller amsterdam hosting
```

## Apply with the GitHub CLI

```sh
gh repo edit sexfrance/velordp-cli \
  --description "VeloRDP CLI: manage Linux VPS, LXC containers and VDS servers in Amsterdam from the terminal. List, start, stop, reboot, reinstall, extend and upgrade servers, order new ones with price-first confirmation and idempotency keys, SSH in with the right port, --json for scripts. One static Go binary for Linux, macOS, Windows. MIT." \
  --homepage "https://velordp.cloud/docs/api" \
  --add-topic velordp,cli,command-line,golang,vps,lxc,kvm,vds,linux-server,cloud-cli,devops,sysadmin,ssh,rest-api-client,infrastructure,automation,reseller,amsterdam,hosting
```

## Also worth switching on

- Releases: tag `v0.1.0`; the Release workflow builds everything with GoReleaser and creates a draft release. Read it, then press Publish. `install.sh` and `install.ps1` work from the first published release.
- Issues (on by default) for questions and bug reports.
- A social preview image (Settings, General): 1280 x 640, dark blue, `velordp servers list`.
