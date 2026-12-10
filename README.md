<p align="center"><img src="assets/banner.png" alt="velordp: Manage VeloRDP servers from your terminal" width="100%"></p>

# velordp-cli

**The VeloRDP command line: manage Linux VPS, LXC containers and VDS servers in Amsterdam from your terminal.** List, start, stop, reboot, reinstall, extend, upgrade and label servers, read or reset their root password, order new ones paid from your balance, manage your SSH keys and webhooks, read the catalogue and your balance, and `velordp ssh` straight into any server, shared-IPv4 containers included. One static binary for Linux, macOS and Windows. Free and open source (MIT), by [VeloRDP](https://velordp.cloud).

[![CI](https://github.com/sexfrance/velordp-cli/actions/workflows/ci.yml/badge.svg)](https://github.com/sexfrance/velordp-cli/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.24%2B-00ADD8?logo=go&logoColor=white)](go.mod)

```sh
curl -fsSL https://raw.githubusercontent.com/sexfrance/velordp-cli/main/install.sh | sh
velordp login
velordp servers list
velordp ssh web-01
```

<p align="center"><img src="assets/demo.png" alt="velordp-cli example" width="90%"></p>

It is a thin, careful client for the [VeloRDP public API](https://velordp.cloud/docs/api) (REST, JSON, bearer tokens with scopes). Anything that costs money shows the exact price first and asks before it pays; every paid call carries an `Idempotency-Key`, so a retry after a dropped connection never charges twice. Add `--json` to any command and pipe it into `jq` or your own scripts.

## Contents

- [Install](#install)
- [Log in](#log-in)
- [Everyday commands](#everyday-commands)
- [Reinstall and root passwords](#reinstall-and-root-passwords)
- [Order, extend and upgrade safely](#order-extend-and-upgrade-safely)
- [SSH into any server](#ssh-into-any-server)
- [SSH keys and webhooks](#ssh-keys-and-webhooks)
- [JSON output and scripting](#json-output-and-scripting)
- [Shell completion](#shell-completion)
- [Tokens, scopes and where the token is stored](#tokens-scopes-and-where-the-token-is-stored)
- [Rate limits and retries](#rate-limits-and-retries)
- [Exit codes and environment variables](#exit-codes-and-environment-variables)
- [Build from source](#build-from-source), [contributing](#contributing) and [license](#license)

## Install

**Linux and macOS** (amd64 and arm64). Puts `velordp` in `/usr/local/bin` when it can write there, otherwise in `~/.local/bin`. It checks the download against the published SHA-256 checksums and never asks for sudo:

```sh
curl -fsSL https://raw.githubusercontent.com/sexfrance/velordp-cli/main/install.sh | sh
```

**Windows** (PowerShell, no administrator rights needed):

```powershell
irm https://raw.githubusercontent.com/sexfrance/velordp-cli/main/install.ps1 | iex
```

**Packages and archives.** Every [release](https://github.com/sexfrance/velordp-cli/releases) has `.tar.gz` and `.zip` archives, `.deb`, `.rpm` and `.apk` packages (with shell completions) and a `checksums.txt`.

**With Go** (1.24 or newer):

```sh
go install github.com/sexfrance/velordp-cli@latest   # installs as velordp-cli; rename to velordp if you like
```

Read [install.sh](install.sh) before you pipe it into a shell: it is short and only downloads, checks and copies one file.

## Log in

Create a token in the dashboard under [Settings > API](https://velordp.cloud/settings?tab=api), then:

```sh
velordp login                                  # paste the token; input is hidden
echo "$VELORDP_TOKEN" | velordp login --with-token   # from a script or a secret store
```

The token is checked with the API before it is saved; any token can log in, whatever its scopes, and `velordp token` shows what yours may do. `velordp logout` removes it from this computer (the token keeps working until you revoke it in the dashboard).

## Everyday commands

```sh
velordp servers list                         # your servers (terminated ones hidden; --all shows them)
velordp servers list --shared                # plus the servers other accounts share with you
velordp servers list --label "ACME Ltd"      # one client's servers
velordp servers get web-01                   # details, forwarded ports, live CPU, memory and disk
velordp servers start|stop|reboot web-01
velordp servers reinstall web-01 --os ubuntu-24.04     # erases the disk; asks first
velordp servers credentials web-01           # the root login (owner only)
velordp servers password-reset web-01        # a new root password; files are not touched
velordp servers delete web-01                # terminates for good; asks first
velordp servers label web-01 "ACME Ltd"      # your client reference (--clear removes it)
velordp catalog                              # plans, OS images, billing cycles
velordp catalog plans --category lxc
velordp balance
velordp token                                # the token in use: scopes, expiry, account
velordp account
```

Wherever a command takes `<server>` you can type its **name**, its **IPv4**, its **client label**, its **full id** or the **first characters of its id** (4 or more). Servers shared with you by another account are found the same way; if one of yours has the same name, yours is picked. If a name still matches more than one server, you are shown the candidates and asked for the id.

`stop` asks the operating system to shut down cleanly and switches the server off if it has not stopped after a minute. `delete` leaves a server alone when it is still being set up or busy with another change, and exits with code 4 so a script can simply run it again a few minutes later. A server already deleted in the control panel needs nothing more: `delete` says so and exits with 0.

## Reinstall and root passwords

`velordp servers reinstall web-01 --os ubuntu-24.04` asks first, starts the rebuild and waits for it (several minutes), then prints the new root login. Ctrl+C stops the waiting, never the rebuild; the password is always in the control panel too, on the server's Access tab.

How the login reaches you depends on what the token may do:

- **You own the server and the token has `servers:credentials`**: the API answers at once with a task, velordp follows it (`still running (2 minutes so far)`), then reads the new login with `servers credentials`.
- **Otherwise**: velordp asks the API to answer only once the rebuild is done, with the new login in that answer if you may log in to the server. That is one long call (up to 15 minutes), as in velordp 0.1.
- **`--no-wait`**: the rebuild starts and velordp returns at once with the task id. Follow it later with `velordp servers tasks get web-01 <task-id> --wait`, then `velordp servers credentials web-01`.

```text
$ velordp servers reinstall db-01 --os debian-13 --yes
Reinstall db-01 (198.51.100.7) with debian-13.
Everything on its disk is erased. It keeps its IP address. This takes several minutes.
Rebuild started (task 0d9c8b7a-6f5e-4d3c-2b1a-0f9e8d7c6b5a). Waiting for it (up to 20 minutes); Ctrl+C stops the waiting, not the rebuild.
  still running (1 minute so far)
Done: db-01 now runs debian-13.

New login (also in the control panel, on the server's Access tab):
  user:     root
  password: Xq7-example-not-real
  connect:  ssh root@198.51.100.7
```

`velordp servers credentials <server>` shows the stored root login of a server you own (each read is noted in the server's Activity log). `velordp servers password-reset <server>` sets a new one without touching files, programs or settings; the old password stops working. On a container the new password can take a minute to arrive, and velordp says so.

## Order, extend and upgrade safely

Ordering, extending and upgrading through the API is for **approved resellers** (apply in the dashboard under Reseller) and needs a token with the `orders` scope. Every paid command works the same way:

1. It asks the API for the exact price first, with your discount, and says whether your balance covers it. Nothing is charged.
2. It asks you to confirm. `--yes` answers for you; `--dry-run` stops after the price.
3. It pays once. The call carries an `Idempotency-Key` and the price you confirmed (`expectedAmountCents`), so you are never charged a different amount: if the price changed in between, nothing is charged and you are told the new price.

```sh
velordp orders create --plan lxc-micro --os ubuntu-24.04 --cycle monthly
velordp orders create --plan kvm-basic --os debian-13 --hostname web-01 --label "ACME Ltd" --wait
velordp orders create --plan lxc-micro --os ubuntu-24.04 --dry-run --json
velordp orders create --plan lxc-micro --os ubuntu-24.04 --promo-code WINTER26
velordp orders create --plan lxc-micro --os ubuntu-24.04 --expected-amount 1.61 --yes   # scripts: only at this price
velordp orders get <order-id> --wait         # follow setup until every server is active
velordp orders list                          # newest first, 20 a page (--limit, --cursor, --all)
velordp servers extend web-01 --months 3
velordp servers upgrade web-01               # lists the upgrades, priced
velordp servers upgrade web-01 --plan kvm-plus
```

```text
$ velordp orders create --plan lxc-micro --os ubuntu-24.04 --cycle monthly
Order: 1 x lxc-micro, ubuntu-24.04, monthly
Price: 1.61 EUR now (list 1.79 EUR, Reseller: -10 %)
Your balance is 125.50 EUR, which covers it.
Pay 1.61 EUR from your balance and place the order? [y/N]
```

Billing cycles: `monthly`, `quarterly`, `annually`, `custom-N` (N months, 1 to 12) or `hourly` (pay as you go, charged from the balance as it runs; the balance must hold the first hour of every server). Custom builds take `--vcpu`, `--ram` and `--storage`; add-ons go in `--addons '{"dedicatedIpv4":1}'`. A promo code (`--promo-code`) is used when it saves more than your reseller or loyalty discount; they never add up.

`--hostname` is used exactly as you type it: lowercase letters, digits, hyphens and dots (Windows RDP: up to 15 characters, no dots). Anything else is refused at the price check, before anything is charged. While your balance is on hold for a payment check, orders stop at the price check too, with a link to support.

**If a paid command is interrupted** before the answer arrives, it prints the `Idempotency-Key` it used. Run the same command again with `--idempotency-key <key>`: the API carries it out once at most and answers with the first result. Keys are kept for 24 hours.

## SSH into any server

```sh
velordp ssh web-01                    # ssh root@203.0.113.42
velordp ssh shared-lxc-01             # ssh -p 20022 root@203.0.113.10 (shared IPv4: forwarded port)
velordp ssh web-01 uptime             # run one command
velordp ssh -l deploy web-01 -i ~/.ssh/deploy_ed25519 -L 8080:localhost:80
velordp ssh --print web-01            # print the command instead of running it
```

Servers with their own IPv4 listen on port 22. A shared-IPv4 LXC container is reached on the first port of its forwarded range; `velordp ssh` reads that port from the API, so you never have to look it up. `velordp servers get` lists every forwarded port of such a container (public port, port inside, protocol). Flags for `velordp` go before the server name; everything after it goes to `ssh` unchanged. It uses the OpenSSH client that ships with Linux, macOS and Windows 10 and later.

## SSH keys and webhooks

```sh
velordp ssh-keys list                        # saved keys and their ids (scope ssh-keys or orders)
velordp ssh-keys add                         # your ~/.ssh/id_ed25519.pub (or id_ecdsa, id_rsa)
velordp ssh-keys add deploy.pub --name deploy
velordp ssh-keys delete deploy               # by id or name; servers that have it keep it
velordp orders create --plan lxc-micro --os ubuntu-24.04 --ssh-key-id <id>

velordp webhooks list
velordp webhooks add https://hooks.example.com/velordp --label "Billing system"
velordp webhooks add https://hooks.example.com/velordp --event server.alert --event server.recovered
velordp webhooks test "Billing system"       # exits 1 when it did not arrive
velordp webhooks rotate-secret <webhook>     # asks first: the old secret stops working at once
velordp webhooks delete <webhook>            # asks first
```

`ssh-keys add` sends only a public key: a file that holds a private key is refused before anything leaves your computer. A webhook's signing secret is shown once, when it is added or rotated; check the `X-VeloRDP-Signature` header of every delivery with it.

## JSON output and scripting

`--json` prints the API's own answer (indented), so no field is lost and new API fields appear without a CLI update. Lists that come in pages (`servers list`, `orders list --all`) are printed as one answer, `{"servers": [...], "nextCursor": null}`, with every item exactly as the API sent it. A followed `reinstall` prints `{"ok", "status", "task", "credentials"}`, the same shape as the API's own waited answer. Prompts and progress go to stderr, so stdout stays clean JSON. Errors with `--json` are printed to stderr as `{"error": {"code": "...", "message": "..."}}`, using the API's stable error codes.

```sh
velordp servers list --status active --json | jq -r '.servers[] | "\(.name) \(.ip) \(.port // 22)"'
velordp servers get web-01 --json | jq '.status.cpuPercent'
```

Commands never wait for input without a terminal: a paid or destructive command without `--yes` stops with exit code 3 and changes nothing. See [examples/](examples) for scripts that order and wait, renew servers that expire soon and reboot one client's servers.

## Shell completion

Completion knows the commands, flags, your server names, plan ids and image ids:

```sh
velordp completion bash > /etc/bash_completion.d/velordp      # or ~/.local/share/bash-completion/completions/velordp
velordp completion zsh > "${fpath[1]}/_velordp"
velordp completion fish > ~/.config/fish/completions/velordp.fish
velordp completion powershell | Out-String | Invoke-Expression
```

The `.deb`, `.rpm` and `.apk` packages install bash, zsh and fish completion for you.

## Tokens, scopes and where the token is stored

| Scope | What it lets the CLI do |
|---|---|
| any token, no scope | `login`, `token` |
| `servers:read` | `servers list`, `servers get`, `servers tasks get`, `catalog`, `ssh` |
| `servers:power` | `servers start`, `stop`, `reboot` |
| `servers:provision` | `servers reinstall`, `servers delete`, `servers label` |
| `servers:credentials` | `servers credentials` (owner only), `servers password-reset`, and the login printed after a followed `reinstall` |
| `billing:read` | `balance`, `orders list`, `orders get` |
| `orders` | `orders create`, `servers extend`, `servers upgrade`, `servers label`, `balance`, `orders list`, `ssh-keys list` (approved resellers) |
| `ssh-keys` | `ssh-keys list`, `add`, `delete` |
| `webhooks` | `webhooks list`, `add`, `test`, `rotate-secret`, `delete` |
| `account:read` | `account` (with the full e-mail address; `token` shows it masked) |

Scopes are fixed when a token is created. A command that needs a scope the token lacks gets a clear `insufficient_scope` error naming it; create a new token with it.

`velordp login` saves the token in your user config directory, in a file only you can read (mode `0600` in a `0700` folder on Linux and macOS; your user profile's permissions on Windows):

| System | File |
|---|---|
| Linux | `~/.config/velordp/config.json` (or `$XDG_CONFIG_HOME/velordp/config.json`) |
| macOS | `~/Library/Application Support/velordp/config.json` |
| Windows | `%AppData%\velordp\config.json` |

`--token` or `VELORDP_TOKEN` take precedence over the saved token, which is handy in CI.

## Rate limits and retries

The API allows **100 requests a minute per token**; some calls have their own limits, such as 60 orders an hour and 300 extensions and upgrades an hour per account, 300 password reads an hour per account and 10 password resets an hour per server. When a limit is reached, the API always says how long to wait (`Retry-After`). The CLI never tries again sooner: it waits that long and tries again, up to 3 times, which is safe because a limited request was refused before it ran. When the wait is longer than a minute (an hourly limit), it does not sit it out: it stops, says when to try again, and exits with code 4. While it follows a task or an order, it also reads the `RateLimit-Remaining` and `RateLimit-Reset` headers: when the per-minute budget is used up, it waits for the reset before it checks again.

Reads, deletes, labels and paid calls (with their idempotency key) are also retried after network errors and `502`/`503`/`504`. Power actions, reinstalls, password resets and new webhooks are **never** repeated automatically: a second reboot would reboot again. If one of those times out, the CLI tells you to check the server first.

## Exit codes and environment variables

| Exit code | Meaning |
|---|---|
| 0 | Done |
| 1 | The API refused or the request failed (the message says why) |
| 2 | Wrong command or flags |
| 3 | Not confirmed: nothing was changed |
| 4 | Not now: nothing was changed, and the same command can simply be run again later (the server is still being set up or busy with another change, a rate limit was reached, or an earlier run with the same idempotency key is still being processed) |
| 130 | Interrupted with Ctrl+C |

| Variable | Use |
|---|---|
| `VELORDP_TOKEN` | API token (instead of the saved one) |
| `VELORDP_API_URL` | Another API address, for testing (default `https://velordp.cloud/api/v1`) |
| `VELORDP_CONFIG` | Another config file path |

## Build from source

```sh
git clone https://github.com/sexfrance/velordp-cli
cd velordp-cli
go test ./...
go build -o velordp .
```

Releases are built by [GoReleaser](https://goreleaser.com) from [.goreleaser.yaml](.goreleaser.yaml): static binaries (`CGO_ENABLED=0`) for Linux, macOS and Windows on amd64 and arm64.

## Contributing

Issues and pull requests are welcome. Run `go vet ./...` and `go test ./...` before you send a change; the tests run every command against an in-memory fake of the API, so they need no token and no network. API questions: [velordp.cloud/docs/api](https://velordp.cloud/docs/api). Account or server problems: [open a ticket](https://velordp.cloud/dashboard/support), real people answer.

## License

[MIT](LICENSE), by [VeloRDP](https://velordp.cloud). Related: [terraform-provider-velordp](https://github.com/sexfrance/terraform-provider-velordp) and the [velordp.cloud Ansible collection](https://github.com/sexfrance/ansible-collection-velordp).
