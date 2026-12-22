#!/usr/bin/env bash
# Stop hook: before Claude finishes, run every strictcheck step and, if the
# report is not ok, send Claude back to fix it (exit 2; Claude sees stderr).
#
# When the report is ok but has advisory findings (review, coverage), Claude
# is sent back once to put them in its summary, and again only when the
# findings change.
#
# A passing state is remembered in .git/strictcheck-ok, so a turn that
# changed no file since the last passing run does not run the tests again.
# Every file counts, not only Go code: tests read testdata and embedded files.
# The first line of that file is the state, the second the findings reported.
# STRICTCHECK overrides the command, as in check-after-edit.sh.
set -u -o pipefail
command -v jq >/dev/null || { echo "check-before-stop.sh: jq is not installed" >&2; exit 1; }

# Claude is already continuing because this hook stopped it once; let it
# stop now rather than loop. The report it was given is still unresolved,
# and says so in the transcript.
[ "$(jq -r '.stop_hook_active // false')" = true ] && exit 0

cd "${CLAUDE_PROJECT_DIR:-.}" || exit 1

stamp="" state=""
if stamp=$(git rev-parse --git-path strictcheck-ok 2>/dev/null); then
	# If any part fails (no commit yet, an unreadable file), state stays
	# empty and nothing is remembered.
	state=$({
		git rev-parse HEAD &&
			git diff --binary --no-ext-diff --no-textconv HEAD &&
			git ls-files --others --exclude-standard -z &&
			git ls-files --others --exclude-standard -z | xargs -0 -r git hash-object --
	} 2>/dev/null | git hash-object --stdin) || state=""
	if [ -n "$state" ] && [ -f "$stamp" ] && [ "$(sed -n 1p "$stamp")" = "$state" ]; then
		exit 0
	fi
fi

# shellcheck disable=SC2086 # STRICTCHECK may be a command with arguments
if out=$(${STRICTCHECK:-go tool strictcheck} -format text 2>&1); then
	findings=$(grep -E '\[(review|coverage)/[a-z-]+\] ' <<<"$out")
	[ -n "$findings" ] || { [ -n "$state" ] && printf '%s\n' "$state" >"$stamp"; exit 0; }
	# Line numbers are left out, so code moving does not count as a change.
	seen=$(sed -E 's/(:[0-9]+)+: \[/: [/' <<<"$findings" | git hash-object --stdin 2>/dev/null)
	reported=""
	[ -n "$stamp" ] && [ -f "$stamp" ] && reported=$(sed -n 2p "$stamp")
	[ -n "$stamp" ] && printf '%s\n%s\n' "$state" "$seen" >"$stamp"
	[ -n "$seen" ] && [ "$seen" = "$reported" ] && exit 0
	printf 'All checks pass, but strictcheck has advisory findings. Fix those that are mistakes, and list the rest in your summary to the user, each with one line on why the change is right:\n%s\n' "$findings" >&2
	exit 2
fi
printf 'Not done: strictcheck reports problems. Fix them, then finish:\n%s\n' "$out" >&2
exit 2
