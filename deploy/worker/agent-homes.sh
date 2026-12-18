#!/bin/sh
# Makes any missing agent home in the worker container's volume
# (docs/worker-container.md). Installed root-owned as
# /usr/local/sbin/mergepace-agent-homes; the entrypoint runs it at start
# with sudo -n, which the worker may do with no arguments only.
#
# A volume keeps the files it started with, so one made by an older image
# has no home for a newer agent user (e.g. mpagent-planner). A volume that
# starts empty (container services that don't copy the image's files into
# it) gets the worker's home as the image has it: the worker's, 711, with
# the root-owned agents folder and every agent home.
#
# It runs as root in a folder the worker owns, so it follows nothing the
# worker could plant: it takes no arguments, reads no environment (its own
# PATH, never sudo's, which has the worker's ~/.local/bin), changes the
# volume's own folder only while it's empty, works only inside the
# root-owned agents folder by relative names, and never changes anything
# that's already there.
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
umask 077

volume=/home/worker
agents=$volume/agents

fail() {
	echo "$*" >&2
	exit 1
}

[ $# -eq 0 ] || fail "mergepace-agent-homes takes no arguments."

# An empty volume: make it the worker's home, as in the image. Only when
# nothing is in it (a disk's lost+found aside), so a home in use is never
# changed.
cd -P "$volume" 2>/dev/null || fail "there's no $volume folder, so no agent home was made: mount the volume there (docs/worker-container.md)."
[ "$(pwd -P)" = "$volume" ] || fail "$volume isn't a plain folder, so no agent home was made."
empty=''
if [ -z "$(ls -A -I lost+found .)" ]; then
	empty=1
	chown -h worker:worker .
	chmod 711 .
fi
# The agents folder is root's, so the worker can't add or swap anything in
# it. If something else is there already, the checks below refuse it.
if [ ! -e agents ] && [ ! -L agents ]; then
	mkdir -m 755 agents
fi
cd -P "$agents" 2>/dev/null || fail "there's no $agents folder, so no agent home was made: set the container up again (docs/worker-container.md)."
# The folder must be the real one (not a link the worker swapped in) and
# root's, so the worker can't add or swap anything in it.
[ "$(pwd -P)" = "$agents" ] || fail "$agents isn't a plain folder, so no agent home was made."
[ "$(stat -c '%u %F' .)" = "0 directory" ] || fail "$agents isn't owned by root, so no agent home was made."

for u in mpagent-builder mpagent-reviewer mpagent-planner; do
	entry=$(getent passwd "$u") || continue
	userhome=$(printf '%s\n' "$entry" | cut -d : -f 6)
	[ "$userhome" = "$agents/$u" ] || continue
	# Anything at all there (a folder, a file, a link) is left alone.
	if [ -e "$u" ] || [ -L "$u" ]; then
		continue
	fi
	mkdir -m 700 "$u"
	chown -h "$u:$u" "$u"
	[ -n "$empty" ] || echo "made the home for $u: sign it in once, the worker's next lines give the command"
done
if [ -n "$empty" ]; then
	echo "the volume was empty, so it was filled as in the image (the worker's home and the agent homes); the agent's tool installs next."
fi
