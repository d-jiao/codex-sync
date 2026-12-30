#!/bin/sh
# Check for install-agent.sh: launchd really runs the agent, but under a
# throwaway label and HOME with a stub binary, then it is removed again.
set -eu

installer="$(cd "$(dirname "$0")" && pwd)/install-agent.sh"
label="com.codex-sync.test.$$"
root=$(mktemp -d "${TMPDIR:-/tmp}/codex-sync-agent-test.XXXXXX")
# Characters that break naive quoting in sh, sed or XML.
HOME="$root/it's a \"home\" & more"
export HOME
unset CODEX_HOME
stub="$HOME/bin dir/codex-sync"
calls="$root/calls"
log="$HOME/Library/Logs/codex-sync.log"
plist="$HOME/Library/LaunchAgents/$label.plist"
mkdir -p "$HOME/bin dir"

cleanup() {
  launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true
  rm -rf "$root"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# run_case PULL_EXIT WANT_CALLS WANT_JOB_EXIT [installer options]
run_case() {
  pull_exit=$1 want=$2 want_exit=$3
  shift 3
  rm -f "$calls" "$log"
  cat > "$stub" <<STUB
#!/bin/sh
[ "\$1" = --version ] && exit 0
echo "\$1 \$2 \${CODEX_HOME:-}" >> "$calls"
echo "ran \$1"
echo "note \$1" >&2
[ "\$1" = pull ] && exit $pull_exit
exit 0
STUB
  chmod +x "$stub"
  sh "$installer" --label "$label" "$@" >/dev/null

  tries=0
  until launchctl print "gui/$(id -u)/$label" | grep -q 'last exit code = [0-9]'; do
    tries=$((tries + 1))
    [ "$tries" -le 100 ] || fail "launchd never finished the job"
    sleep 0.2
  done
  got_exit=$(launchctl print "gui/$(id -u)/$label" | sed -n 's/.*last exit code = \([0-9]*\).*/\1/p')
  got=$(sed 's/ *$//' "$calls" | paste -sd ';' -)
  [ "$got" = "$want" ] || fail "calls: got '$got', want '$want'"
  [ "$got_exit" = "$want_exit" ] || fail "exit code: got $got_exit, want $want_exit"
  grep -q 'ran pull' "$log" && grep -q 'note pull' "$log" || fail "the log lacks the output"
}

rejects() {
  if sh "$installer" --label "$label" "$@" >/dev/null 2>&1; then fail "accepted: $*"; fi
  [ ! -e "$plist" ] || fail "wrote an agent for: $*"
}

rejects --binary "$root/missing"
printf '#!/bin/sh\necho "push failed" >&2\nexit 1\n' > "$stub"
chmod +x "$stub"
rejects --binary "$stub"
printf '#!/bin/sh\nexit 0\n' > "$stub"
rejects --binary "$stub" --at 24:00
rejects --binary "$stub" --at 3
rejects --binary
rejects --nonsense
(PATH=/usr/bin:/bin:/usr/sbin:/sbin; rejects)
(CODEX_HOME=relative; export CODEX_HOME; rejects --binary "$stub")

run_case 0 'pull -q;push -q' 0 --binary "$stub"
run_case 3 'pull -q' 3 --binary "$stub"

# Found on PATH, reinstalled over the running label, custom time and home.
PATH="$HOME/bin dir:$PATH"
CODEX_HOME="$root/it's & codex"
export PATH CODEX_HOME
run_case 0 "pull -q $CODEX_HOME;push -q $CODEX_HOME" 0 --at 08:09
[ "$(plutil -extract StartCalendarInterval.Hour raw "$plist")" = 8 ] || fail "wrong hour"
[ "$(plutil -extract StartCalendarInterval.Minute raw "$plist")" = 9 ] || fail "wrong minute"

sh "$installer" --label "$label" --uninstall >/dev/null
[ ! -e "$plist" ] || fail "the agent file is still there"
if launchctl print "gui/$(id -u)/$label" >/dev/null 2>&1; then fail "the agent is still loaded"; fi
sh "$installer" --label "$label" --uninstall >/dev/null || fail "a second uninstall failed"
echo "install-agent.sh OK"
