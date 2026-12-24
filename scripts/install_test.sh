#!/bin/sh
set -eu

repo_root=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
stage=$(mktemp -d "${TMPDIR:-/tmp}/tsplex-install-test.XXXXXX")
trap 'rm -rf "$stage"' EXIT HUP INT TERM
mkdir -p "$stage/archive/service" "$stage/root"
printf '#!/bin/sh\n' > "$stage/archive/tsplex"
printf '#!/bin/sh\n' > "$stage/archive/tsplexd"
cp "$repo_root/systemd/tailmixd.service.in" "$stage/archive/service/tsplexd.service.in"
cp "$repo_root/launchd/io.github.maisem.tailmixd.plist.in" "$stage/archive/service/io.github.e-c-g.tsplexd.plist.in"
tar -czf "$stage/tsplex_linux_amd64.tar.gz" -C "$stage/archive" \
	tsplex tsplexd service/tsplexd.service.in \
	service/io.github.e-c-g.tsplexd.plist.in

DESTDIR="$stage/root" "$repo_root/scripts/install.sh" \
	--archive "$stage/tsplex_linux_amd64.tar.gz" --version v1.2.3

test "$(readlink "$stage/root/usr/local/lib/tsplex/current")" = versions/v1.2.3
test "$(readlink "$stage/root/usr/local/bin/tsplex")" = /usr/local/lib/tsplex/current/tsplex
test -x "$stage/root/usr/local/lib/tsplex/versions/v1.2.3/tsplexd"
grep -q 'ExecStart=/usr/local/lib/tsplex/current/tsplexd' \
	"$stage/root/etc/systemd/system/tsplexd.service"

DESTDIR="$stage/root" "$repo_root/scripts/install.sh" \
	--archive "$stage/tsplex_linux_amd64.tar.gz" --version v1.2.4
test "$(readlink "$stage/root/usr/local/lib/tsplex/current")" = versions/v1.2.4
test -x "$stage/root/usr/local/lib/tsplex/versions/v1.2.3/tsplexd"

printf 'different\n' > "$stage/root/usr/local/lib/tsplex/versions/v1.2.4/tsplex"
if DESTDIR="$stage/root" "$repo_root/scripts/install.sh" \
	--archive "$stage/tsplex_linux_amd64.tar.gz" --version v1.2.4 \
	>"$stage/reinstall.out" 2>&1; then
	echo "installer accepted a conflicting existing version" >&2
	exit 1
fi
