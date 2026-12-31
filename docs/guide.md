# codex-sync guide

**English** | [简体中文](guide.zh-CN.md)

The details behind the [README](../README.md): storage options, scheduling, and
exactly what each command does to your files.

- **Setting up:** [storage providers](#storage-providers) ·
  [the init wizard](#the-init-wizard) ·
  [building from source](#building-from-source) · [daily sync](#daily-sync) ·
  [macOS and Windows](#syncing-between-macos-and-windows)
- **Using it:** [commands](#commands) ·
  [choosing what to sync](#choosing-what-to-sync) ·
  [desktop app](#seeing-pulled-threads-in-the-desktop-app) ·
  [troubleshooting](#troubleshooting)
- **What happens to your files:** [push](#push) · [undoing a forced push](#undoing-a-forced-push) ·
  [pull](#pull) · [conflicts](#conflicts) ·
  [first pull](#first-pull-onto-a-machine-that-already-has-files)

## Storage providers

| Provider | Free tier | Best for |
|---|---|---|
| **Cloudflare R2** (recommended) | 10 GB storage, 1M writes, 10M reads/month, no egress fees | personal use |
| **AWS S3** | 5 GB for 12 months, then ~$0.023/GB | AWS users |
| **Google Cloud Storage** | 5 GB, 5K writes, 50K reads/month | GCP users |
| **S3-compatible** | varies | Backblaze B2, MinIO, Wasabi, DigitalOcean Spaces, self-hosted |
| **WebDAV** | your own server | Nextcloud / ownCloud users |

Storage needs scale with your conversation history: `sessions/` and
`archived_sessions/` range from a few MB to a few hundred MB on a long-lived
install, which fits in every free tier above.

Steps for Cloudflare R2 are in the [README](../README.md#quick-start). For the
others:

<details>
<summary><b>AWS S3</b></summary>

1. [S3 Console](https://s3.console.aws.amazon.com/s3/bucket/create) → Create bucket
2. [IAM Security Credentials](https://console.aws.amazon.com/iam/home#/security_credentials) → Create access keys

You'll need: Access Key ID, Secret Access Key, Region.
</details>

<details>
<summary><b>Google Cloud Storage</b></summary>

1. [Cloud Storage](https://console.cloud.google.com/storage/create-bucket) → Create bucket
2. [Service Accounts](https://console.cloud.google.com/iam-admin/serviceaccounts) → Create service account with the **Storage Object Admin** role → Create JSON key

You'll need: Project ID and the service-account JSON file (or run `gcloud auth application-default login`).
</details>

<details>
<summary><b>S3-compatible</b> (Backblaze B2, MinIO, Wasabi, DigitalOcean Spaces, …)</summary>

Any provider with an S3-compatible API works through the **S3-compatible
(custom endpoint)** option. Create a bucket and an application key with your
provider, then pass its S3 endpoint URL:

```bash
codex-sync init --provider s3-compatible --endpoint https://s3.us-west-004.backblazeb2.com
```

You'll need: Endpoint URL, Access Key ID, Secret Access Key, Bucket. The signing
region is auto-detected from the endpoint (e.g. `us-west-004`); providers that
ignore it get `auto`.

For servers that don't resolve buckets as subdomains (Ceph RGW, MinIO without
wildcard DNS), add `--use-path-style` to address objects as
`endpoint/bucket/key` instead of `bucket.endpoint/key`:

```bash
codex-sync init --provider s3-compatible --endpoint https://ceph.example.com --use-path-style
```

It is off by default and not needed for Backblaze B2, Wasabi or DigitalOcean
Spaces. Custom endpoints also relax the AWS SDK's default integrity-checksum
headers, which some providers reject; AWS S3 itself is unaffected.
</details>

<details>
<summary><b>WebDAV</b> (Nextcloud, ownCloud, …)</summary>

No bucket to create — point at your existing server.

1. Nextcloud: Settings → Security → Devices & sessions → **Create app password**
2. Note your WebDAV URL: `https://your-server/remote.php/dav/files/USERNAME/`

You'll need: WebDAV URL, Username, App password. The wizard creates a
`codex-sync` subdirectory for you.

Object names are percent-encoded per path segment, so attachments whose names
contain spaces, `#`, `?` or `%` upload, list and download correctly.
</details>

## The init wizard

The wizard walks you through:

1. **Storage provider** and its credentials (all of them can also be passed as
   flags — see `codex-sync init --help`).
2. **Encryption key.** *Passphrase* (recommended, at least 12 characters):
   the same passphrase produces the same key on every machine, so there is
   nothing to copy around. *Random key*: no passphrase to remember, but you
   must copy `~/.codex-sync/age-key.txt` to each machine yourself.
3. **Connection test** against the bucket.
4. **Sync scope** — `full` (everything in the table under
   [What gets synced](../README.md#what-gets-synced)) or `sessions` (conversations only).
   Skip the question with `--scope full` or `--scope sessions`.

## Building from source

Needs [Go](https://go.dev/dl/) 1.24 or newer.

```bash
git clone https://github.com/d-jiao/codex-sync
cd codex-sync
make build && make install    # installs ~/.local/bin/codex-sync (override with INSTALL_DIR=...)
codex-sync --version
```

## Daily sync

**macOS (launchd):**

```bash
curl -fsSLO https://raw.githubusercontent.com/d-jiao/codex-sync/main/scripts/launchd/install-agent.sh
sh install-agent.sh               # install and run once
sh install-agent.sh --uninstall   # remove
```

From a source checkout, `make install-launchd` builds and installs the binary
first, then runs the same script; `make uninstall-launchd` removes the agent.

This registers a per-user launchd agent
(`~/Library/LaunchAgents/com.codex-sync.daily.plist`) that runs
`codex-sync pull -q && codex-sync push -q` right away, then daily at 03:00 (`--at HH:MM` to
change it) and at every login. Output goes to `~/Library/Logs/codex-sync.log`; when a file
fails, the job exits non-zero and the log says which file and why.

The scheduled job never passes `push --force`: an unattended run must not be
the thing that deletes remote files. It pulls first anyway, which restores
anything you deleted locally, so deleting a file on every machine is a
deliberate `codex-sync push --force`.

launchd jobs do not see your shell environment. If you use a custom Codex home,
run `CODEX_HOME=/path/to/home sh install-agent.sh` — the value is baked into
the agent at install time (run it again to change it). There is no
scheduler built into the CLI itself.

**Windows (Task Scheduler):** download
[`install-task.ps1`](../scripts/windows/install-task.ps1), then run it in PowerShell:

```powershell
powershell -ExecutionPolicy Bypass -File install-task.ps1              # install and run once
powershell -ExecutionPolicy Bypass -File install-task.ps1 -Uninstall   # remove
```

It registers a task for your user, without administrator rights, that pulls and
then pushes daily at 03:00, or as soon as you are signed in after a missed run.
The log is `%USERPROFILE%\.codex-sync\sync.log`. `CODEX_HOME` is baked in when it
is set. A PowerShell window may flash briefly when the task starts.

## Syncing between macOS and Windows

Conversations travel both ways. A project in `/Users/you/code/app` on the Mac is
expected in `C:\Users\you\code\app` on the PC. If you keep projects elsewhere, give
the location the same name on both machines in `~/.codex-sync/config.yaml`:

```yaml
path_map:
  'D:\work': WORK      # on the PC; on the Mac: ~/work: WORK
```

- Only the paths are translated. The project files themselves are not synced; use
  Git for those.
- Paths inside prose and command output arrive on Windows with forward slashes
  (`C:/Users/you/...`), which are valid there. Working directories get backslashes.
- `config.toml` often holds commands and sandbox settings that suit one system
  only. When mixing systems, choose `--scope sessions`, or run
  `codex-sync paths remove config.toml`.
- A file whose name Windows does not allow (`a:b`, `NUL`, a trailing dot) is
  reported as an error on Windows instead of being stored under another name.

## Commands

| Command | What it does |
|---|---|
| `init` | Set up storage, key and scope (interactive wizard) |
| `push` | Upload local changes; report files removed locally (`--force` deletes them remotely) |
| `pull` | Download remote changes; merge, conflict or trash as described [below](#pull) |
| `desktop refresh` | Make pulled threads visible in the ChatGPT desktop app |
| `status` | Show pending local changes |
| `diff` | Show differences between local and remote |
| `conflicts` | List and resolve `.conflict.*` sidecars |
| `paths` | Manage sync paths and exclude filters |
| `trash` | List (`trash list`) or restore (`trash restore <batch>`) remote copies of files a forced push deleted |
| `reset` | Remove local config, key and sync state (keeps `trash/`) |
| `update` | Update to the latest release (verifies `checksums.txt`) |
| `changelog` | Show release history |

Every command takes `-q` / `--quiet` for scripts. Errors are still printed to
stderr, and a push or pull with any failed file exits non-zero, so
`pull -q && push -q` stops at the first problem.

### Useful flags

```bash
codex-sync pull --dry-run         # preview downloads, merges, conflicts and removals
codex-sync pull --force           # skip the first-pull confirmation prompt
codex-sync pull --no-delete       # never move local files to the trash
codex-sync pull --desktop         # refresh the desktop app after a successful pull

codex-sync push --force           # also delete the remote copies of files deleted locally

codex-sync init --passphrase      # re-enter the passphrase only (keeps storage config)
codex-sync init --force           # start over: overwrite config and key
codex-sync init --scope sessions  # conversations only

codex-sync reset                  # remove config.yaml, age-key.txt, state.json
codex-sync reset --remote         # …and delete every object in the bucket
```

`reset` never touches `~/.codex` and never touches `~/.codex-sync/trash/`, so
files an earlier pull removed stay recoverable. Run `codex-sync init` afterwards
to set up again.

## Choosing what to sync

```bash
codex-sync paths                    # list sync paths and exclude filters
codex-sync paths add <path>         # add a path under ~/.codex
codex-sync paths remove <path>      # stop syncing a path
codex-sync paths exclude <glob>     # skip a glob pattern inside a synced directory
codex-sync paths unexclude <glob>   # remove a glob filter
codex-sync paths reset              # back to the defaults
```

Excludes are globs matched against paths relative to `~/.codex` and can also be
edited directly in `~/.codex-sync/config.yaml`:

```yaml
exclude:
  - "*.tmp"
  - "attachments/**"
  - "skills/**/node_modules/**"
```

The scope chosen at `init` is a ceiling: under `sessions` scope, `paths add`
rejects a path outside the conversation set rather than silently widening it.

## Push

Uploads files whose content changed since the last sync. A file that still has
a live `.conflict.*` sidecar is skipped and reported as an error until you
resolve it with `codex-sync conflicts`; the sidecar itself is never uploaded.

**Files deleted locally are not deleted remotely by default.** A stale
checkout, a restored backup or a half-configured `sync_paths` would otherwise
erase the copy every other machine pulls from. Push lists them instead:

```
2 file(s) deleted locally are still in storage:
  • sessions/rollout-2026-09-12.jsonl
  • memories/old-note.md
  Run codex-sync push --force to delete them remotely too.
```

`push --force` deletes them, but still refuses to remove an object that
another machine has replaced since your last sync — that file is reported as a
conflict and left in storage. Pull it first, then push again. The check runs
again right before each delete. Files are deleted ten at a time.

**Compressed sessions are not changes.** Codex compresses a session after a
week without activity (`.jsonl` becomes `.jsonl.zst`) and unpacks it when you
continue it. codex-sync treats both as the same session and always stores the
plain text, so paths are translated either way. Versions up to 0.2.0 stored the
compressed file as a separate one: upgrade every machine, push once, and
`push --force` removes those leftovers.

Storage that reports no object versions (some WebDAV servers) can only be
guarded by timestamps, and those deletes are listed separately:

```
1 file(s) were deleted remotely without a version check:
  • memories/old-note.md
  Your storage reports no version for these objects, so a copy another
  device uploaded in the last moments may have been removed with them.
```

### Undoing a forced push

Those checks cannot rule out every race with another device, so every object a
forced push removes is copied to `_trash/<batch>/` in the same bucket first,
still encrypted. A delete whose copy cannot be written does not happen at all:

```
✓ Copies of the 2 deleted file(s) are in _trash/20260920-141500Z/ on the remote.
  They stay until you remove them or a bucket lifecycle rule expires them.
```

Those copies are outside the sync set: pull never downloads them, and a bucket
holding nothing else still counts as empty, so it cannot delete anything
locally. To undo a deletion:

```bash
codex-sync trash list                        # batches, with counts and sizes
codex-sync trash restore 20260920-141500Z    # copy them back to their keys
codex-sync pull                              # bring the files down again
```

Restoring skips any file another device has re-created since — that newer
version wins — and reports what it left alone. Nothing prunes the recycle bin
automatically; delete old batches yourself, or give the `_trash/` prefix a
lifecycle rule (R2, S3 and GCS all support expiry by age) so copies age out
after, say, 30 days. `reset --remote` removes them along with everything else.

## Pull

![What pull does with each file: download, conflict, merge, move to trash, or keep and report](images/pull-decisions.en.svg)

- **New and changed remote files are downloaded.**
- **Both sides changed → conflict.** The local file is kept and the remote copy
  is saved next to it as `<file>.conflict.<timestamp>`. Sidecars are local
  only: never uploaded, tracked, or removed by a later pull.
- **`session_index.jsonl` and `history.jsonl` are merged**, not conflicted: the
  remote and local copies are unioned (by thread id, latest `updated_at` wins;
  by distinct line ordered by `ts`), written back locally, and pushed as the
  union next time. Both machines converge byte-for-byte.
- **Files that vanished from the remote** (deleted or archived on the other
  machine) are moved to `~/.codex-sync/trash/<timestamp>/` — but only when
  unchanged locally since the last sync. Locally modified files stay put and
  are reported. `--no-delete` disables this, `--dry-run` previews it. Nothing
  references the trash, so old batches are safe to delete.
- **A changed session arrives as plain `.jsonl`,** replacing the compressed file
  if there was one. Codex compresses it again later by itself.
- **An empty remote never removes anything.**
- **Pull writes are atomic and stay inside `~/.codex`.** Each file is written
  to a temporary file and renamed into place, so an interrupted pull leaves
  either the old file or the new one. A path that crosses a symlink is
  refused and reported rather than followed, which matches push: it skips
  symlinks instead of uploading what they point at.

## Conflicts

```bash
codex-sync conflicts                # interactive
codex-sync conflicts --list         # just list
codex-sync conflicts --keep local   # keep every local version
codex-sync conflicts --keep remote  # keep every remote version
```

Interactive keys: **l** keep local, **r** keep remote, **d** show diff,
**s** skip, **q** quit. Resolving a conflict removes the sidecar; the next push
publishes whichever version you kept.

## First pull onto a machine that already has files

When `~/.codex` already has content, pull:

1. shows what would be overwritten, kept, merged or downloaded;
2. asks whether to **back up**, **overwrite** or **abort**;
3. on *back up*, copies the existing files to `~/.codex.backup.<timestamp>`
   first. The backup holds the same set of files a push would upload, so
   `auth.json`, the SQLite databases and anything you excluded stay out of it.

`pull --dry-run` shows the preview without changing anything; `pull --force`
skips the prompt (for scripts).

## Seeing pulled threads in the desktop app

**Why this step exists.** The ChatGPT desktop app keeps its own thread catalog.
After a one-time full build it only looks at threads newer than the last one it
saw, so a thread that arrives via sync — whose timestamps are older — never
appears in the sidebar on its own. Codex itself never re-reads the synced
index either, so pulled threads also show up unnamed in the CLI.

**What to do.** Quit the ChatGPT app, then either:

```bash
codex-sync pull --desktop      # pull, then refresh
codex-sync desktop refresh     # refresh only, after an earlier pull
```

Relaunch the app and the pulled threads appear, with their names.

**What the refresh does**, in order:

1. Backs up the Codex databases and `session_index.jsonl` to
   `~/.codex-sync/db-backup-<timestamp>/` (`--no-backup` skips this).
2. Runs the app's own engine once so it indexes every rollout on disk. The
   report names the engine it used.
3. Copies thread names from the synced `session_index.jsonl` into the engine
   database for threads that have none (`--no-names` skips this).
4. Schedules the app's full catalog sweep for its next launch.
5. Puts threads into the app's project for the folder they were started in
   (`--no-projects` skips this).

**Good to know:**

- It refuses to run while the ChatGPT app or any `codex` process is open, since
  they hold the databases.
  `pull --desktop` still completes the pull in that case, then reports the
  running app and exits non-zero — so `pull --desktop && push` stops there;
  quit the app and run `codex-sync desktop refresh`.
- It is safe to run repeatedly.
- Projects are not synced: add each folder as a project in the app on every
  machine, then run the refresh. The app itself keeps threads that were there
  before the project out of it, which is what step 5 corrects.
- A thread you move out of a project stays out on later refreshes. The first
  refresh cannot tell your choice from the app's, so it may put back a thread
  you had moved out before. Archived threads are included.
- If pulled threads still do not appear, turn off the app's remote connection
  to the other machine. While both are on, the app lists each thread twice and
  may not show the local copy.
- A project linked to one in your ChatGPT account is not just a folder: removing
  it in the app can delete the online project and its chats.
- On Windows the app's engine is found under `%LOCALAPPDATA%\OpenAI\Codex\bin`,
  where the app puts it on first launch. An app set to run its agent in WSL keeps
  its threads in WSL, which this does not reach.
- The engine used is the ChatGPT app's bundled one; `--codex-bin` or
  `$CODEX_BIN` override it. A different engine version may migrate every Codex
  database, which is why all of them are backed up (except the engine's log
  store).
- Backups accumulate — each run writes a full copy, well over 100 MB with a
  large history — and nothing references them, so old `db-backup-*`
  directories are safe to delete.

## Troubleshooting

**Wrong passphrase on a new machine.** `init` verifies the passphrase against
the bucket and offers to retry; afterwards, re-enter it without redoing the
storage setup:

```bash
codex-sync init --passphrase
```

**Forgot the passphrase.** It is never stored anywhere, and the encrypted
files cannot be recovered without it. Start over:

```bash
codex-sync reset --remote   # delete remote files and local config/key/state (trash/ kept)
codex-sync init             # set up again with a new passphrase
codex-sync push             # re-upload from this machine
```

**A thread I continued on both Macs came back as a conflict.** Expected: two
machines appended to the same rollout file between syncs. Pick a side with
`codex-sync conflicts`; the other transcript is in the sidecar. Avoid resuming
the same thread on two machines between syncs.

**Pulled threads are missing from the desktop app.** See
[Seeing pulled threads in the desktop app](#seeing-pulled-threads-in-the-desktop-app).
If `desktop refresh` says the app is running, quit it (and any `codex` process)
and run it again.

**The daily job stopped syncing.** Check `~/Library/Logs/codex-sync.log` (macOS)
or `%USERPROFILE%\.codex-sync\sync.log` (Windows);
the last lines name the file that failed and why. An unresolved conflict makes
push fail until you run `codex-sync conflicts`.

**Getting back a file that pull removed.** Look in
`~/.codex-sync/trash/<timestamp>/`; files keep their relative path.
