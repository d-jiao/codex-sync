#!/bin/sh
# Registers a daily launchd agent that runs codex-sync pull, then push.
#
# Self-contained: it needs only an installed codex-sync binary, not the source
# tree. The counterpart of scripts/windows/install-task.ps1. The agent belongs
# to the current user and runs right away, daily, and at every login. Push is
# skipped when pull fails. CODEX_HOME is baked in when it is set, because
# launchd jobs do not see the shell environment.
set -eu

label=com.codex-sync.daily
binary=
at=03:00
uninstall=

usage() {
  cat <<USAGE
Usage: sh install-agent.sh [options]

  --binary PATH   codex-sync binary to run (default: the one on your PATH)
  --at HH:MM      daily start time, 24-hour clock (default: 03:00)
  --label NAME    launchd label (default: com.codex-sync.daily)
  --uninstall     remove the agent
  -h, --help      show this help
USAGE
}

die() {
  echo "install-agent.sh: $*" >&2
  exit 1
}

while [ $# -gt 0 ]; do
  case "$1" in
    --binary | --at | --label)
      [ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"
      case "$1" in
        --binary) binary=$2 ;;
        --at) at=$2 ;;
        --label) label=$2 ;;
      esac
      shift 2
      ;;
    --uninstall) uninstall=1; shift ;;
    -h | --help) usage; exit 0 ;;
    *) usage >&2; die "unknown option: $1" ;;
  esac
done

[ "$(uname -s)" = Darwin ] || die "launchd exists only on macOS"
[ "$(id -u)" -ne 0 ] || die "run this as yourself, without sudo"
case "$label" in
  *[!A-Za-z0-9._-]*) die "--label may contain only letters, digits, '.', '_' and '-'" ;;
esac

domain="gui/$(id -u)"
plist="$HOME/Library/LaunchAgents/$label.plist"
log="$HOME/Library/Logs/codex-sync.log"

# bootout returns before launchd has let go of the job, and a bootstrap in that
# window fails with "Input/output error", so wait until the label is gone.
unload() {
  launchctl bootout "$domain/$label" 2>/dev/null || true
  tries=0
  while launchctl print "$domain/$label" >/dev/null 2>&1; do
    tries=$((tries + 1))
    [ "$tries" -le 50 ] || die "launchd did not unload $label"
    sleep 0.2
  done
}

if [ -n "$uninstall" ]; then
  unload
  rm -f "$plist"
  echo "Removed $label"
  exit 0
fi

case "$at" in
  [01][0-9]:[0-5][0-9] | 2[0-3]:[0-5][0-9]) ;;
  *) die "--at must be HH:MM on a 24-hour clock, got '$at'" ;;
esac
hour=${at%:*}
minute=${at#*:}

if [ -z "$binary" ]; then
  binary=$(command -v codex-sync) || die "codex-sync is not on your PATH; pass --binary PATH"
fi
case "$binary" in
  /*) ;;
  *) binary="$PWD/$binary" ;;
esac
[ -f "$binary" ] && [ -x "$binary" ] || die "not an executable file: $binary"
# A quarantined download is blocked by macOS, which would fail silently at 03:00.
"$binary" --version >/dev/null ||
  die "$binary does not run; if you downloaded it, try: xattr -d com.apple.quarantine \"$binary\""

case "${CODEX_HOME:-}" in
  '' | /*) ;;
  *) die "CODEX_HOME must be an absolute path, got '$CODEX_HOME'" ;;
esac

mkdir -p "$HOME/Library/LaunchAgents" "$HOME/Library/Logs"
tmp=$(mktemp "${TMPDIR:-/tmp}/codex-sync-agent.XXXXXX")
trap 'rm -f "$tmp"' EXIT

# plutil fills in the values, so a path may contain spaces, quotes or '&'. The
# binary reaches sh as $0 rather than inside the command, for the same reason.
cat > "$tmp" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/sh</string>
    <string>-c</string>
    <string>"$0" pull -q &amp;&amp; "$0" push -q</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>StartCalendarInterval</key>
  <dict/>
</dict>
</plist>
PLIST
plutil -insert Label -string "$label" "$tmp"
plutil -insert ProgramArguments.3 -string "$binary" "$tmp"
plutil -insert StartCalendarInterval.Hour -integer "${hour#0}" "$tmp"
plutil -insert StartCalendarInterval.Minute -integer "${minute#0}" "$tmp"
plutil -insert StandardOutPath -string "$log" "$tmp"
plutil -insert StandardErrorPath -string "$log" "$tmp"
if [ -n "${CODEX_HOME:-}" ]; then
  plutil -insert EnvironmentVariables -xml '<dict/>' "$tmp"
  plutil -insert EnvironmentVariables.CODEX_HOME -string "$CODEX_HOME" "$tmp"
fi
plutil -lint -s "$tmp"

unload
install -m 644 "$tmp" "$plist"
launchctl bootstrap "$domain" "$plist"

echo "Installed $label: runs now, daily at $at and at login"
echo "  binary: $binary"
[ -z "${CODEX_HOME:-}" ] || echo "  CODEX_HOME: $CODEX_HOME"
echo "  log: $log"
[ -f "$HOME/.codex-sync/config.yaml" ] ||
  echo "  codex-sync is not set up yet: run 'codex-sync init' or the job will fail"
