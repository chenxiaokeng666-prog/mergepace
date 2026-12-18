#!/bin/sh
# Starts the Mergepace worker in its container (docs/worker-container.md).
#
#   docker run … <image> --code BCDF-GHJK
#
# First start: installs the worker's agent into the volume (in the
# background, once mergepace setup has picked it), then runs mergepace
# setup with the code. A start with working keys in the volume starts the
# worker (mergepace work) and doesn't send the code.
#
# A code is sent to the server at most once (a hash of it is kept in the
# volume). When it fails (wrong, expired, never approved), or the keys
# expire later, the container says what to do and waits, so --restart
# never sends the same dead code over and over (wrong codes count against
# the server's try limit for this address).
#
# On a container service whose volumes start empty, or whose instances are
# replaced at any time (docs/worker-container.md, "Run it on Cloud Run"):
# an empty volume is filled as in the image, and the keys come from a file
# in the platform's secret store (MERGEPACE_KEYS_FILE), made once with
#
#   docker exec mergepace-worker mergepace-entrypoint --print-keys
#
# from a container set up with a code. The file must be closed to the agent
# users; one they could read isn't used.
set -eu

say() { echo "mergepace container: $*" >&2; }

keys="$HOME/.config/mergepace"

# print_keys writes the worker's keys and settings as one JSON object,
# {"<file>": <its contents>}, for the platform's secret store. Only into a
# pipe or a file, never onto a terminal, and only keys that work.
print_keys() {
	if [ -t 1 ]; then
		say "--print-keys prints the worker's keys: send them straight to your secret store, not to the screen (docs/worker-container.md, \"Run it on Cloud Run\")."
		exit 2
	fi
	if ! mergepace work --print --json 2>/dev/null | jq -e '.keys_work == true' >/dev/null; then
		say "this container has no working keys to print: start it with the line from Mergepace's Team tab first, and press Approve."
		exit 1
	fi
	cd "$keys"
	set -- worker-*.json
	[ ! -e work.json ] || set -- work.json "$@"
	jq -n 'reduce inputs as $f ({}; .[input_filename] = $f)' "$@"
	exit 0
}

code=''
while [ $# -gt 0 ]; do
	case "$1" in
	--print-keys)
		[ $# -eq 1 ] || { say "--print-keys takes nothing else."; exit 2; }
		print_keys
		;;
	--code)
		[ $# -ge 2 ] || { say "--code needs a value. Copy the whole line from Mergepace's Agents screen."; exit 2; }
		code=$2
		shift 2
		;;
	--code=*)
		code=${1#--code=}
		shift
		;;
	*)
		say "unknown option $1. Copy the line from Mergepace's Agents screen: it ends with --code <code>."
		exit 2
		;;
	esac
done

# A volume made by an older image has no home for a newer agent user:
# the root-owned mergepace-agent-homes makes any missing one (the sudo rule
# lets the worker run exactly it, with no arguments). If it can't, the
# worker itself names any agent user that isn't ready.
if made=$(sudo -n /usr/local/sbin/mergepace-agent-homes 2>&1); then
	[ -z "$made" ] || printf '%s\n' "$made" | while IFS= read -r line; do say "$line"; done
else
	made=$(printf '%s' "$made" | tr '\n' ' ')
	say "couldn't make the missing agent homes (${made:-sudo failed}); starting anyway."
fi

# The worker's own folders, as in the image (an empty volume has none):
# keys and settings open only to the worker, the agent's tool open to the
# agents to run. Folders that are there already keep their modes.
for d in .config:700 .config/mergepace:700 .cache:700 .local:755 .local/bin:755; do
	[ -d "$HOME/${d%:*}" ] || mkdir -m "${d#*:}" "$HOME/${d%:*}" || say "couldn't make ~/${d%:*}; starting anyway."
done

# info prints mergepace's answer about this worker as JSON (mergepace
# work --print --json): its agent, the agent adapter's commands, and
# whether the volume's keys work. jq reads it; nothing here repeats
# mergepace's own rules.
info() { mergepace work --print --json 2>/dev/null; }

# install_agent waits until the worker's agent is chosen (the answer names
# it once work.json does), then runs the agent's own install command, from
# the agent adapter, if its check fails. The worker checks the agent again
# every minute, so it notices without a restart.
install_agent() {
	tries=0
	until answer=$(info) && printf '%s' "$answer" | jq -e '.agent != ""' >/dev/null; do
		tries=$((tries + 1))
		[ "$tries" -lt 360 ] || return 0 # 30 minutes: setup didn't finish
		sleep 5
	done
	check=$(printf '%s' "$answer" | jq -r '.check // ""') || return 0
	install=$(printf '%s' "$answer" | jq -r '.install // ""') || return 0
	if [ -z "$check" ] || [ -z "$install" ]; then
		return 0 # any other command: nothing to install
	fi
	if sh -c "$check" >/dev/null 2>&1; then
		return 0
	fi
	say "installing the agent into the volume: $install"
	if sh -c "$install" >&2; then
		say "the agent is installed. Sign it in once as each agent user: the worker's next lines give the commands, and it notices within a minute."
	else
		# Single quotes inside the command become '\'' so the line stays whole.
		quoted=$(printf '%s' "$install" | sed "s/'/'\\\\''/g")
		say "installing the agent failed. Run it yourself: docker exec -it ${MERGEPACE_CONTAINER:-mergepace-worker} sh -c '$quoted'"
	fi
}

# In a subshell, so it isn't a child of mergepace (which never collects
# it): tini adopts and reaps it.
(install_agent &)

# keys_work is true when the volume has a key for this server
# (MERGEPACE_URL) that hasn't expired, as mergepace setup counts them: only
# then can the worker start without a code.
keys_work() { info | jq -e '.keys_work == true' >/dev/null; }

# wait_here prints what to do and keeps the container up without trying
# again, so --restart can't send anything to the server over and over.
wait_here() {
	for line in "$@"; do say "$line"; done
	if [ -n "$from_file" ]; then
		say "On Mergepace's Team tab, press Add an agent and start a container with the new line on your own machine, then save its keys in the secret again (docs/worker-container.md, \"Run it on Cloud Run\")."
	else
		say "On Mergepace's Agents screen, press Add agents to make a new line, then run: docker rm -f ${MERGEPACE_CONTAINER:-mergepace-worker}, and the new line."
	fi
	exec sleep infinity
}

# closed_to_agents is true when only the worker and root can read the file
# $1: the file itself, or a folder on its way, is closed to everyone else.
# The agent users are neither, so they can't read it. Anything it can't
# tell counts as open.
closed_to_agents() {
	me=$(id -u)
	p=$(readlink -f -- "$1") || return 1
	# The file: no read for its group or others.
	m=$(stat -L -c '%u %a' -- "$p") || return 1
	if shut "$m" 4; then
		return 0
	fi
	# A folder on its way: no way through for its group or others.
	d=$p
	while [ "$d" != / ]; do
		d=$(dirname -- "$d")
		m=$(stat -c '%u %a' -- "$d") || return 1
		if shut "$m" 1; then
			return 0
		fi
	done
	return 1
}

# shut "<uid> <mode>" bit: the owner is the worker or root, and bit (4
# read, 1 through) is off for the group and for others. The group counts
# whichever it is: its bits also hold any extra access list's widest grant.
shut() {
	set -- $1 "$2"
	[ "$1" = "$me" ] || [ "$1" = 0 ] || return 1
	mode=$(printf '%04d' "$2")
	group=$(printf '%s' "$mode" | cut -c 3)
	other=$(printf '%s' "$mode" | cut -c 4)
	[ $(((group | other) & $3)) -eq 0 ]
}

# load_keys puts the keys and settings from the keys file $1 (made with
# --print-keys) into the volume, over any there. It uses the file only when
# the worker can read it and the agent users can't; otherwise it says what
# to do and the container starts as without it.
load_keys() {
	file=$1
	if [ ! -e "$file" ]; then
		say "there's no keys file at $file (MERGEPACE_KEYS_FILE): mount the secret with the keys there, or leave MERGEPACE_KEYS_FILE out. Starting without it."
		return 1
	fi
	if [ ! -r "$file" ]; then
		say "the worker can't read the keys file $file: let the worker (user $(id -u)) read it, and only the worker. Starting without it."
		return 1
	fi
	if ! closed_to_agents "$file"; then
		say "the keys file $file isn't used, because the agent users could read it: mount it in /etc/mergepace-worker, which only the worker can open, or let only the worker read it. Starting without it."
		return 1
	fi
	if ! jq -e 'type == "object" and length > 0
		and all(keys[]; test("^(work|worker-[a-z]+)[.]json$"))
		and all(.[]; type == "object")' "$file" >/dev/null 2>&1; then
		say "the keys file $file isn't one made with mergepace-entrypoint --print-keys: save the keys in the secret again (docs/worker-container.md, \"Run it on Cloud Run\"). Starting without it."
		return 1
	fi
	for name in $(jq -r 'keys[]' "$file"); do
		tmp=$(mktemp "$keys/.keys-XXXXXX") || return 1
		if ! jq --arg n "$name" '.[$n]' "$file" >"$tmp" || ! chmod 600 "$tmp" || ! mv -f "$tmp" "$keys/$name"; then
			rm -f "$tmp"
			say "couldn't save the keys from $file in the volume. Starting without them."
			return 1
		fi
	done
	say "using the keys in $file."
}

from_file=''
if [ -n "${MERGEPACE_KEYS_FILE:-}" ] && load_keys "$MERGEPACE_KEYS_FILE"; then
	from_file=1
fi

if keys_work; then
	# Set up: start the worker. The code is never sent again.
	[ -z "$code" ] || say "this container is set up already, so the code isn't used again. Starting the worker."
	exec mergepace work
fi

if [ -n "$from_file" ]; then
	wait_here "the keys in $MERGEPACE_KEYS_FILE have expired (or are for another server)."
fi

if [ -z "$code" ]; then
	if ls "$keys"/worker-*.json >/dev/null 2>&1; then
		wait_here "this container's keys have expired (or are for another server)."
	fi
	wait_here "this container isn't set up yet: its line ends with --code <code>."
fi

# A code is sent to the server once: a hash of it is kept in the volume
# before it's used, so a restart (or keys that expire later) never sends
# the same code again. Wrong codes count against the server's tries for
# this address.
used="$keys/code-used"
hash=$(printf '%s' "$code" | sha256sum | cut -d ' ' -f 1)
if [ -r "$used" ] && [ "$(cat "$used")" = "$hash" ]; then
	if ls "$keys"/worker-*.json >/dev/null 2>&1; then
		wait_here "this container's keys have expired (or are for another server), and the code in its line was used already."
	fi
	wait_here "the code in this container's line was used already, and setting up didn't finish."
fi
mkdir -p "$keys"
printf '%s\n' "$hash" >"$used"

# Setup runs the worker itself once it's approved. It runs in the
# background so this shell can wait for its answer, and passes docker stop
# on to it once (tini signals only this shell: a second SIGTERM would make
# the worker quit at once), then waits for it to finish: the worker gives
# its task back before the container ends. The trap is set before setup
# starts, so a stop that comes first is never missed.
stopping=''
pid=''
sent=''
forward() {
	[ -n "$pid" ] && [ -z "$sent" ] || return 0
	sent=1
	kill -TERM "$pid" 2>/dev/null || :
}
trap 'stopping=1; forward' TERM INT
if [ -n "$stopping" ]; then
	rm -f "$used" # stopped before the code was sent: it can still be used
	exit 0
fi
mergepace setup --server "$MERGEPACE_URL" --code "$code" &
pid=$!
[ -z "$stopping" ] || forward
status=0
wait "$pid" || status=$?
while kill -0 "$pid" 2>/dev/null; do
	# A signal ended the wait early: wait for setup to finish.
	status=0
	wait "$pid" || status=$?
done
trap - TERM INT
if [ -n "$stopping" ] || keys_work; then
	exit "$status" # stopped, or set up: a restart starts the worker again
fi
if ls "$keys"/worker-*.json >/dev/null 2>&1; then
	wait_here "this container's keys have expired (or were refused by the server)."
fi
wait_here "setting up with the code failed (the reason is above), and the same code won't be tried again." \
	"If Mergepace couldn't be reached, check the server's address and the network first."
