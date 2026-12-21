#!/usr/bin/env bash
# Build, sign (ad-hoc on macOS) and launch one Ardea development build.
# Watch mode rebuilds and restarts whenever a Go file changes.
set -u
cd "$(dirname "$0")/.."
. tools/dev_launch.sh

bin=${ARDEA_DEV_BIN:-/tmp/ardea-dev}
launch_log=${ARDEA_DEV_LOG:-/tmp/ardea-dev.log}

use_color=0
if [ -t 1 ] && [ -z "${NO_COLOR+x}" ] && [ "${TERM:-}" != dumb ]; then
	use_color=1
fi

say() {
	local tone=$1
	shift
	local mark='==>' text="$*"
	if [ "$use_color" -eq 1 ]; then
		local prefix='' reset=$'\033[0m'
		case "$tone" in
		building) prefix=$'\033[1;34m' ;;
		ok) prefix=$'\033[1;32m' ;;
		wait) prefix=$'\033[1;33m' ;;
		change) prefix=$'\033[1;36m' ;;
		fail) prefix=$'\033[1;31m' ;;
		dim) prefix=$'\033[2m' ;;
		esac
		mark="${prefix}==>${reset}"
		text="${prefix}${text}${reset}"
	fi
	printf '%s %s\n' "$mark" "$text"
}

stop() {
	dev_launch_stop
}

extra_args=()
mode="watch"
while [ $# -gt 0 ]; do
	case "$1" in
	--once)
		mode="once"
		shift
		;;
	--)
		shift
		extra_args=("$@")
		break
		;;
	*)
		printf 'usage: %s [--once] [-- app-args...]\n' "$0" >&2
		exit 2
		;;
	esac
done

resolve_library_args() {
	local lib="${ARDEA_DEV_LIBRARY:-}"
	if [ -z "$lib" ] && [ -f "$PWD/test-lib/ardea.toml" ]; then
		lib="$PWD/test-lib"
	fi
	if [ -n "$lib" ]; then
		printf '%s\n' "-L" "$lib"
	fi
}

build_sign_launch() {
	say building "building ardea-dev (-tags dev) from $PWD"
	SECONDS=0
	if ! go build -tags dev -o "$bin" ./cmd/ardea-desktop; then
		say fail "build failed" >&2
		return 1
	fi
	say ok "build finished in ${SECONDS}s"

	if [ "$(uname -s)" = "Darwin" ] && command -v codesign >/dev/null 2>&1; then
		codesign --force --sign - "$bin" >/dev/null 2>&1 || true
	fi

	local lib_args=()
	while IFS= read -r item; do
		lib_args+=("$item")
	done < <(resolve_library_args)

	: >"$launch_log"
	dev_launch "$bin" "$launch_log" 15 ${lib_args[@]+"${lib_args[@]}"} ${extra_args[@]+"${extra_args[@]}"}
	case "$DEV_LAUNCH_RESULT" in
	started)
		say ok "ardea-dev reported a window; pid $DEV_LAUNCH_PID (log: $launch_log)"
		;;
	*)
		say fail "ardea-dev failed to start; see $launch_log" >&2
		return 1
		;;
	esac
}

one_shot() {
	trap 'stop; exit 0' INT TERM
	if ! build_sign_launch; then
		return 1
	fi
	if [ "$DEV_LAUNCH_RESULT" = started ] && [ -n "$DEV_LAUNCH_PID" ]; then
		local status=0 pid=$DEV_LAUNCH_PID drain=$DEV_LAUNCH_DRAIN
		wait "$pid"
		status=$?
		DEV_LAUNCH_PID=
		[ -z "$drain" ] || wait "$drain" 2>/dev/null || true
		DEV_LAUNCH_DRAIN=
		return "$status"
	fi
}

watch() {
	command -v fswatch >/dev/null 2>&1 || {
		say fail "watch mode needs fswatch (brew install fswatch)" >&2
		return 2
	}
	trap 'stop; exit 0' INT TERM
	build_sign_launch
	say dim "watching . for Go changes (Ctrl-C to stop)"
	while read -r _; do
		say change "change detected; restarting"
		stop
		build_sign_launch
	done < <(fswatch -o -l 0.3 -e '.*' -i '\.go$' -i 'go\.(mod|sum)$' .)
}

if [ "$mode" = "once" ]; then
	one_shot
else
	watch
fi
