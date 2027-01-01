# The administrator's part on Linux, run with sudo. $1 is the person that it is for,
# $2 what it does, and $3 Docker's own installer, or nothing when Docker is here
# already. $4 is the note that lies there from when this begins until Docker runs.
set -eu
# The person sees nothing of what these programs say. It is the reason if one fails,
# in words that this script reads too.
exec 2>&1
export LC_ALL=C DEBIAN_FRONTEND=noninteractive
person=$1
script=$3
trap '[ $? = 0 ] || exit 70' EXIT
# apt uses the terminal. The sudo of newer Ubuntus stops everything here at that, and lets
# only this script go on. So nothing that it starts can be stopped that way.
trap '' TTOU TTIN

if [ "$2" = card ]; then
	# Who may use the graphics card for more than pictures.
	for group in render video; do
		if getent group "$group" >/dev/null; then usermod -aG "$group" "$person"; fi
	done
	exit 0
fi

# While a system updates itself in the background, nobody else can install anything.
# That takes minutes, so whatever did not get its turn is tried again.
patiently() {
	for _ in $(seq 200); do
		said=$("$@" 2>&1) && return
		case $said in *"Could not get lock"* | *"Unable to lock"*) sleep 3 ;; *) break ;; esac
	done
	echo "$said"
	return 1
}

if [ -n "$script" ]; then
	(: >"$4") || : # where not even the administrator may write in there, it goes on without
	patiently sh "$script" --no-autostart
	# This has started a Docker for the whole system. Whoever may use that one can do
	# everything here, so it is switched off: the person gets one of their own. One that
	# holds something is in use, and stays.
	if [ -z "$({ docker ps --all --quiet; docker images --quiet; docker volume ls --quiet; } 2>/dev/null)" ]; then
		systemctl disable --now docker.service docker.socket || :
		rm -f /var/run/docker.sock
	fi
fi

# What a Docker without the administrator's rights needs.
if command -v apt-get >/dev/null 2>&1; then
	[ -n "$script" ] || patiently apt-get -qq update || : # Docker's installer has just done it
	patiently apt-get -y -qq install uidmap dbus-user-session iptables
elif command -v dnf >/dev/null 2>&1; then
	dnf -y -q install shadow-utils iptables >/dev/null
fi
for file in /etc/subuid /etc/subgid; do
	if ! grep -q "^$person:" "$file" 2>/dev/null; then
		touch "$file"
		first=$(awk -F: 'BEGIN { m = 100000 } $2 + $3 > m { m = $2 + $3 } END { print m }' "$file")
		echo "$person:$first:65536" >>"$file"
	fi
done

# Without this no workbench could be kept to its share of the processors.
mkdir -p /etc/systemd/system/user@.service.d
cat >/etc/systemd/system/user@.service.d/memql-cockpit.conf <<'END'
# Written by MemQL Cockpit: a person's own Docker may limit what it runs.
[Service]
Delegate=cpu cpuset io memory pids
END
systemctl daemon-reload
loginctl enable-linger "$person"
