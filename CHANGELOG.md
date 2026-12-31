# Changelog

## [Unreleased]

## [0.2.1] - 2026-12-30

**Upgrade every machine.** Older versions keep uploading compressed sessions as separate files.

### Added

- `scripts/launchd/install-agent.sh`: sets up daily sync on macOS from a downloaded binary, without the source code. `--at HH:MM` changes the time and `--uninstall` removes the agent. `make install-launchd` now uses it.
- `desktop refresh` and `pull --desktop` put threads into the ChatGPT app's project for the folder they were started in. The app leaves out threads that were on the machine before the project was added. Threads you move out of a project stay out, and `--no-projects` skips the step.

### Changed

- The README is a short landing page. Storage providers, scheduling, sync rules and troubleshooting moved to `docs/guide.md`, also in Chinese.
- `push --force` deletes in parallel (ten files at a time). It still copies each file to the recycle bin and checks its version first. Uploads are recorded before deleting starts, so interrupting a long delete does not repeat them.

### Fixed

- Codex now compresses sessions that have been idle for a week (`.jsonl` becomes `.jsonl.zst`). Each one looked like a deleted file plus a new one, so a push could re-upload the whole history and offer to delete it. Both forms are now one session, stored in the bucket as plain text under its `.jsonl` name.
- Paths inside compressed sessions were uploaded untranslated, so those sessions opened with the wrong folder on a machine with another home directory. After upgrading, the machine the paths belong to uploads such sessions once more. `push --force` then removes the outdated compressed uploads, keeping copies in the recycle bin.
- `desktop refresh` and `pull --desktop` had no effect on the sidebar of current ChatGPT app versions: the app moved its thread catalog from `sqlite/codex-dev.db` to `sqlite/codex.db`, and only the old file was reset. Both are now reset and backed up, the report names the file, and the checkpoint of an interrupted scan is cleared so the next scan starts over.
- `desktop refresh` and `pull --desktop` could leave pulled sessions out without an error. The ChatGPT app moved its engine, so whatever `codex` was on `PATH` ran instead, and an outdated one skips newer sessions. The new location is used, the report names the engine, and an app whose engine cannot be found is now an error. Sessions from a model provider missing from this machine's `config.toml` are indexed too.

## [0.2.0] - 2026-12-30

### Added

- Windows support. Pull and push translate paths between macOS, Linux and Windows inside synced files, at every level of JSON escaping. `desktop refresh` finds the Windows app's engine and its running processes. `scripts/windows/install-task.ps1` registers a daily scheduled task.
- CI runs the test suite on Windows, and an end-to-end test (`-tags=e2e`) that syncs two devices through the real binary and has the Codex engine index the pulled session.

### Fixed

- **Windows binaries up to 0.1.1 corrupted pulled sessions**: `${HOME}` became `C:\Users\you` inside JSON without escaping the backslashes, and local Windows paths were uploaded untranslated. After upgrading, pull such sessions again on a clean Codex home rather than pushing the damaged copies.
- `session_index.jsonl` and `history.jsonl` are merged in their portable form, so an entry that mentions a path is not duplicated when the devices spell it differently.
- Windows: writes retry while a virus scanner briefly holds a file, directory junctions are skipped like symlinks, `paths` accepts backslashes, file names Windows would silently change are refused, the classic console shows colors, and `conflicts` shows file sizes when no `diff` command is installed.

## [0.1.1] - 2026-09-20

### Added

- Release workflow (`.github/workflows/release.yml`): pushing a `v*` tag cross-compiles the six platform binaries with the tag as the version, verifies the built binary reports it and that `checksums.txt` matches, and publishes the GitHub release that `codex-sync update` reads. A tag whose version has no CHANGELOG section fails before anything is built, and a tag containing a hyphen (`v0.2.0-rc.1`) is published as a prerelease so it does not become `releases/latest`.
- `scripts/release-notes.sh`: prints one version's CHANGELOG section, exiting non-zero when that version has no entries.

### Changed

- `make build-all` falls back to `sha256sum` when `shasum` is absent, so the checksums are generated identically on macOS and on a Linux CI runner.
- README documents installing a pre-built binary from the latest release and upgrading with `codex-sync update`, instead of claiming no binaries exist.

## [0.1.0] - 2026-09-20

### Added

- Fork from tawanorg/claude-sync; see NOTICE.
- Codex base directory resolution via `$CODEX_HOME` (falls back to `~/.codex`).
- Codex sync profile (`SyncPaths` / `SessionSyncPaths`) with hard excludes and protected paths for `auth.json` and `installation_id`.
- Merge-on-pull for `session_index.jsonl` and `history.jsonl`: the remote and local copies are unioned instead of one overwriting the other.
- Pull-side removal: local files that vanished from the remote are moved to `~/.codex-sync/trash/<timestamp>/` instead of going stale; `pull --no-delete` opts out.
- `make install-launchd` / `make uninstall-launchd` targets and a daily launchd agent template (`scripts/launchd/com.codex-sync.daily.plist.template`); `CODEX_HOME` is baked into the agent when set at install time.
- Push skips a file that still has a live `.conflict.*` sidecar and reports `unresolved conflict for <path>`; sidecars are hard-excluded and never uploaded, tracked or trashed.
- `push`/`pull` print errors to stderr even with `-q` and exit non-zero when any file failed.
- `codex-sync desktop refresh` and `pull --desktop`: make pulled threads visible in the ChatGPT desktop app (engine re-index, names from `session_index.jsonl`, full catalog sweep on next launch), with a database backup first; refuses while the app is running.
- `push --force`: delete the remote copies of files deleted locally. Without it, push lists them and leaves them in storage.
- Remote recycle bin: `push --force` copies every object it deletes to `_trash/<batch>/` in the bucket before removing it, and abandons a delete whose copy cannot be written. Copies are the stored ciphertext and are excluded from every listing pull works from, so they are never downloaded as files and a bucket holding only copies still counts as empty.
- `codex-sync trash list` and `codex-sync trash restore <batch>`: find the copies a forced push kept and put them back under their original keys. A key that is live again is left alone and reported. Nothing prunes the bin automatically; use a lifecycle rule on the `_trash/` prefix or delete batches yourself.
- Per-file remote version tracking (`remote_version` in `state.json`): the provider's ETag or generation decides whether a remote object changed, falling back to timestamps when a provider does not supply one. Old state files load unchanged.

### Changed

- Push no longer deletes remote objects by default. A stale checkout, a restored backup or a half-configured `sync_paths` can no longer erase the copy other machines pull from; `push --force` opts in.
- `push --force` refuses to delete an object another machine replaced since the last sync (reported as a conflict) and, where the provider supports it, issues the delete conditionally on the object's version. Each object's version is re-read immediately before its delete rather than trusted from the listing taken at the start of the batch, so the guard holds on S3-compatible servers that accept `If-Match` on a DELETE and ignore it. Deletes the provider reported no version for are listed after the push as guarded by timestamps only.
- Pull writes every file atomically through a temporary file and refuses any path that crosses a symlink, instead of following it out of the Codex home. Conflict sidecars get a numeric suffix rather than overwriting an existing sidecar from the same second.
- Push re-checks a file's size and modification time around the upload and leaves it unsynced if Codex appended to it mid-upload, so partial content is never recorded as synchronized.
- A manifest that is listed remotely but cannot be downloaded, decrypted or parsed now fails the pull before anything is written; a missing manifest is still treated as a legacy remote. A failed manifest upload no longer discards the push: the state records `manifest_dirty` and the next push retries it.
- WebDAV percent-encodes each path segment of an object key, so names containing spaces, `#`, `?` or `%` work; PROPFIND hrefs are decoded segment by segment.
- `desktop refresh` finds running Codex processes by executable name via `ps` instead of matching a `pgrep` command-line pattern, so an app bundle under a path containing spaces is detected and a shell that merely mentions the engine path is not.
- The first-pull backup applies the configured excludes, keeping `auth.json`, SQLite databases and excluded paths out of `~/.codex.backup.<timestamp>`.
- `reset` removes `config.yaml`, `age-key.txt` and `state.json` individually and leaves `~/.codex-sync/trash/` intact.
- Merge tie-breaks (same `id` and `updated_at`; equal history `ts`) use the raw line bytes, never arrival order.
- The `logs*` hard exclude is gone (`logs/` and `*.sqlite*` still cover the real targets); `*.conflict.*` is hard-excluded.

### Fixed

- The `init` passphrase prompt said "min 8 chars" while validation requires 12.
- Push records the remote's own timestamp for each uploaded file when it is later
  than the local clock (R2 stamps objects a few milliseconds after the upload
  returns), so the next pull no longer re-downloads files this machine just pushed.
- `conflicts --keep local` now records the remote's hash instead of marking the kept
  file as uploaded, so the next push publishes the kept version (previously it was never
  pushed and the other machine kept its own copy).

### Removed

- The inherited claude-sync documentation pages under `docs/` (`index`, `architecture`,
  `how-it-works`, `security`), the unrelated OpenClaw spec, and `scripts/publish-npm.sh`;
  `docs/security.md` is now a codex-sync security model, and `CONTRIBUTING.md` /
  `SECURITY.md` are new.
- `mcp` command and the `mcp_sync` / `--include-mcp` options — Codex MCP servers live in `config.toml`, which syncs as a plain file.
- `migrate` — was claude-sync's legacy remote-key-layout converter; not applicable to a new fork.
- `rebuild-history` — superseded by merge-on-pull for `history.jsonl` (see Added).
- No built-in `auto` scheduler command — automatic sync runs through the launchd agent (`make install-launchd`) instead.
