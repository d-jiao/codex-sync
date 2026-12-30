# codex-sync

**English** | [简体中文](README.zh-CN.md)

[![CI](https://github.com/d-jiao/codex-sync/actions/workflows/ci.yml/badge.svg)](https://github.com/d-jiao/codex-sync/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Encrypted cross-device sync for [OpenAI Codex](https://github.com/openai/codex)
local state. Start a conversation on one computer, continue it on another; keep your
config, rules, skills and memories in step.

- **Your storage, your key.** Files are compressed and
  [age](https://github.com/FiloSottile/age)-encrypted *before* they leave the
  machine. Your bucket (Cloudflare R2, S3, GCS, any S3-compatible service, or
  WebDAV) never sees their contents.
- **Merge, don't clobber.** Thread names and prompt history are merged across
  machines; a file changed on both sides becomes a conflict you resolve, never a
  silent overwrite.
- **Careful by default.** The first pull offers a backup, removed files go to a
  trash directory, and an empty bucket can never wipe your local files.

![Two Macs push encrypted files to one bucket and pull them back; auth.json and SQLite databases stay on each Mac](docs/images/how-it-works.en.svg)

codex-sync is early software (v0.x) for macOS and Windows: used daily by its author
between two Macs, and tested on Windows in CI. Issues and pull requests are welcome.

## Install

**macOS** (on an Intel Mac, replace `arm64` with `amd64`):

```bash
url=https://github.com/d-jiao/codex-sync/releases/latest/download
curl -fLO $url/codex-sync-darwin-arm64 -fLO $url/checksums.txt
shasum -a 256 --ignore-missing -c checksums.txt
mkdir -p ~/.local/bin
install -m 755 codex-sync-darwin-arm64 ~/.local/bin/codex-sync
```

Make sure `~/.local/bin` is on your `PATH`. If you download with a browser instead,
also run `xattr -d com.apple.quarantine ~/.local/bin/codex-sync`.

**Windows** 10/11, in PowerShell (on an Arm PC, replace `amd64` with `arm64`):

```powershell
$dir = "$env:LOCALAPPDATA\Programs\codex-sync"
$url = "https://github.com/d-jiao/codex-sync/releases/latest/download"
New-Item -ItemType Directory -Force $dir | Out-Null
Invoke-WebRequest "$url/codex-sync-windows-amd64.exe" -OutFile "$dir\codex-sync.exe"
Invoke-WebRequest "$url/checksums.txt" -OutFile "$dir\checksums.txt"
(Get-FileHash "$dir\codex-sync.exe").Hash        # compare with the next line
Select-String windows-amd64 "$dir\checksums.txt"
[Environment]::SetEnvironmentVariable("Path", [Environment]::GetEnvironmentVariable("Path", "User") + ";$dir", "User")
```

The binaries are not signed, so SmartScreen may ask for confirmation. If you run
Codex inside WSL, install the Linux binary there instead. Do not use a Windows
version older than 0.2.0: it writes invalid session files when it pulls.

Open a new terminal and check with `codex-sync --version`. Later,
`codex-sync update` upgrades in place. You can also
[build from source](docs/guide.md#building-from-source).

## Quick start

**1. Create a bucket.** Cloudflare R2 is the easiest choice, and its free 10 GB is
plenty for most histories. In the [dashboard](https://dash.cloudflare.com/), open R2
Object Storage and create a bucket, then under **Manage R2 API Tokens** create a token
with **Object Read & Write** permission. Note the Account ID, Access Key ID and Secret
Access Key. For other services, see
[storage providers](docs/guide.md#storage-providers).

**2. On the first machine:**

```bash
codex-sync init     # storage, passphrase, what to sync
codex-sync push
```

**3. On every other machine**, use the **same passphrase**:

```bash
codex-sync init
codex-sync pull --dry-run     # optional: preview
codex-sync pull
```

If the machine already has Codex files, pull shows what would change and offers to
back them up first. The passphrase is never stored, and your files cannot be recovered
without it.

**4. Optional: [sync daily](docs/guide.md#daily-sync)** with launchd on macOS or Task
Scheduler on Windows. Each has an install script.

## Two things to know

- **Keep every machine on the same Codex version.** An older engine silently hides
  threads written by a newer one.
- **The ChatGPT desktop app does not notice pulled threads on its own.** Quit the app
  and run `codex-sync pull --desktop`, and they appear with their names at the next
  launch. [Why, and what it does](docs/guide.md#seeing-pulled-threads-in-the-desktop-app).

## Everyday use

```bash
codex-sync push               # upload local changes
codex-sync pull               # download remote changes
codex-sync pull --desktop     # …and show new threads in the ChatGPT app (quit it first)
codex-sync status             # what push would upload
codex-sync diff               # local vs remote
codex-sync conflicts          # list and resolve conflicts
```

- **Push never deletes remote files** unless you add `--force`. Even then, an encrypted
  copy stays in the bucket, and `codex-sync trash restore` brings it back.
- **Pull keeps your version when both sides changed** and saves the other one beside it
  for `codex-sync conflicts` to resolve.
- **Files deleted on another machine** move to `~/.codex-sync/trash/`, unless you
  changed them here; then they stay.

The guide has [every command](docs/guide.md#commands), the exact rules for
[push](docs/guide.md#push) and [pull](docs/guide.md#pull), and
[troubleshooting](docs/guide.md#troubleshooting).

## What gets synced

| Path (under `~/.codex` or `$CODEX_HOME`) | Scope | Notes |
|---|---|---|
| `sessions/`, `archived_sessions/` | sessions | your conversations |
| `session_index.jsonl` | sessions | thread names, merged |
| `history.jsonl` | sessions | prompt history, merged |
| `attachments/` | sessions | files you attached to threads |
| `config.toml` | full | providers, MCP servers, project trust |
| `rules/`, `skills/`, `memories/`, `AGENTS.md` | full | |

You choose the scope during `init`: `full` (the default) syncs everything above,
`sessions` only the conversation rows. `codex-sync paths`
[narrows it further](docs/guide.md#choosing-what-to-sync).

**Never synced:** `auth.json` and `installation_id` (your login and device identity),
SQLite databases (Codex rebuilds them), plugins, caches, logs and other runtime state.

Different usernames are fine: home-directory paths are translated on the way, also
[between macOS and Windows](docs/guide.md#syncing-between-macos-and-windows). Your
project files are not synced; use Git for those.

## Security

Files are encrypted locally with age (X25519 / ChaCha20-Poly1305), using a key derived
from your passphrase with Argon2id. The storage provider can see file names, but not
contents. Your storage credentials are kept in plaintext in
`~/.codex-sync/config.yaml`, readable only by your user account.

Details and threat model: [docs/security.md](docs/security.md) and
[SECURITY-AUDIT.md](SECURITY-AUDIT.md). To report a vulnerability, see
[SECURITY.md](SECURITY.md).

## Limitations

- Do not resume the same thread on two machines between syncs. You get a conflict to
  resolve, not a merged transcript.
- Project organization, automations and the memories database live only in SQLite and
  are not synced.
- Windows support is new. `desktop refresh` has not been confirmed against the installed
  Windows desktop app yet; reports are welcome.
- Linux binaries are published and tested, but there is no scheduler or desktop refresh.
- There is no Homebrew or npm package yet.

## Contributing

Bug reports, questions and pull requests are welcome. See
[CONTRIBUTING.md](CONTRIBUTING.md) for the workflow and [CLAUDE.md](CLAUDE.md) for an
architecture tour.

## License

MIT, see [LICENSE](LICENSE). codex-sync is a fork of
[claude-sync](https://github.com/tawanorg/claude-sync) with the sync engine kept and
everything Codex-specific rebuilt; see [NOTICE](NOTICE).
