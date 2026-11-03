#!/bin/sh
# Removes mock (mockctl) from this Mac: everything it changed, then the program.
#
#   sh uninstall.sh [--keep-data] [--yes]
#
# --keep-data keeps your mocks and settings (~/.mockctl) for a later reinstall.
# --yes doesn't ask before deleting them. It works even when the mock program
# is already gone: then it undoes mock's changes with macOS's own tools.
set -eu

purge=yes
yes=no
for arg in "$@"; do
	case $arg in
	--keep-data) purge=no ;;
	--yes | -y) yes=yes ;;
	-h | --help)
		sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'
		exit 0
		;;
	*)
		echo "uninstall: unknown option $arg (see --help)" >&2
		exit 2
		;;
	esac
done

say() { printf '%s\n' "$*"; }
[ "$(uname -s)" = Darwin ] || {
	say "mock runs on macOS only: nothing to do here"
	exit 0
}

label=com.mockctl.serve
plist="$HOME/Library/LaunchAgents/$label.plist"
data="$HOME/.mockctl"
ca_name="mockctl local CA"
port=${MOCKCTL_PROXY_PORT:-8899}
login_keychain="$HOME/Library/Keychains/login.keychain-db"

# Questions and password prompts need the terminal, even if this script's input is not one.
has_tty() { (exec </dev/tty) 2>/dev/null; }
tty_run() {
	if [ ! -t 0 ] && has_tty; then "$@" </dev/tty; else "$@"; fi
}
ask() { # ask "question": yes unless answered otherwise
	[ "$yes" = yes ] && return 0
	printf '%s [y/N] ' "$1"
	a=
	if [ -t 0 ]; then read -r a || a=; elif has_tty; then read -r a </dev/tty || a=; fi
	case $a in [yY]*) return 0 ;; esac
	return 1
}

# The program: on PATH, or where install.sh puts it.
bin=$(command -v mock 2>/dev/null || true)
[ -n "$bin" ] || [ ! -x "$HOME/.local/bin/mock" ] || bin="$HOME/.local/bin/mock"

if [ -n "$bin" ] && "$bin" --version >/dev/null 2>&1; then
	# mock undoes its own changes: the proxy settings from before it, Charles's
	# External Proxy (only if it points at mock), the certificate, the service.
	say "Undoing mock's changes with $bin ..."
	set -- setup uninstall
	[ "$purge" = yes ] && set -- "$@" --purge
	[ "$yes" = yes ] && set -- "$@" --yes
	tty_run "$bin" "$@" || say "(mock setup uninstall reported problems: see above; the checks at the end say what is left)"
else
	say "The mock program isn't here, so its changes are undone with macOS's own tools."

	say "[1/4] Background service"
	launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true
	if [ -f "$plist" ]; then rm -f "$plist" && say "  removed $label"; else say "  none"; fi

	say "[2/4] macOS proxy (network services sending traffic to mock on 127.0.0.1:$port)"
	networksetup -listallnetworkservices 2>/dev/null | tail -n +2 | sed 's/^\*//' | while IFS= read -r svc; do
		for kind in securewebproxy webproxy; do
			info=$(networksetup -get"$kind" "$svc" 2>/dev/null || true)
			if printf '%s\n' "$info" | grep -q '^Enabled: Yes' &&
				printf '%s\n' "$info" | grep -q '^Server: 127.0.0.1$' &&
				printf '%s\n' "$info" | grep -q "^Port: $port\$"; then
				networksetup -set"$kind"state "$svc" off >/dev/null 2>&1 || tty_run sudo networksetup -set"$kind"state "$svc" off >/dev/null
				case $kind in securewebproxy) what=HTTPS ;; *) what=HTTP ;; esac
				say "  $svc: $what proxy to mock off"
			fi
		done
	done
	say "  (proxies elsewhere were left alone; settings you had before mock are not restored, as mock kept those)"

	say "[3/4] Certificate"
	if security find-certificate -c "$ca_name" "$login_keychain" >/dev/null 2>&1; then
		pem=$(mktemp)
		security find-certificate -c "$ca_name" -p "$login_keychain" >"$pem" 2>/dev/null || true
		tty_run security remove-trusted-cert "$pem" 2>/dev/null || true # macOS may ask for your password
		rm -f "$pem"
		for sha in $(security find-certificate -a -Z -c "$ca_name" "$login_keychain" 2>/dev/null | awk '/^SHA-1 hash:/ {print $3}'); do
			security delete-certificate -Z "$sha" "$login_keychain" >/dev/null 2>&1 && say "  removed \"$ca_name\" from your keychain"
		done
	else
		say "  none"
	fi
	say "  mock's signing key may remain: Keychain Access → login → Keys → \"mockctl CA signing key\" (delete it there)"

	say "[4/4] Your mocks and settings ($data)"
	if [ -d "$data" ] && [ "$purge" = yes ]; then
		if ask "  Delete $data (your mocks and settings)?"; then rm -rf "$data" && say "  deleted"; else say "  kept"; fi
	elif [ -d "$data" ]; then
		say "  kept (--keep-data)"
	else
		say "  none"
	fi
fi

# The program itself.
if [ -n "$bin" ]; then
	real=$( (cd "$(dirname "$bin")" && pwd -P) 2>/dev/null)/$(basename "$bin")
	if [ -L "$bin" ] && readlink "$bin" | grep -q /Cellar/; then real=$(readlink "$bin"); fi
	case $real in
	*/Cellar/*)
		say "Removing the program: brew uninstall mockctl"
		brew uninstall mockctl || say "  brew uninstall failed: run it yourself"
		;;
	*)
		dir=$(dirname "$bin")
		rm -f "$dir/mock" "$dir/gomock"
		say "Removed the program: $dir/mock and $dir/gomock"
		;;
	esac
fi

# What is left, if anything.
say ""
left=no
command -v mock >/dev/null 2>&1 && {
	say "⚠ a mock program is still on your PATH: $(command -v mock)"
	left=yes
}
[ -f "$plist" ] && {
	say "⚠ the background service is still there: $plist"
	left=yes
}
security find-certificate -c "$ca_name" "$login_keychain" >/dev/null 2>&1 && {
	say "⚠ mock's certificate is still in your keychain (Keychain Access → login → \"$ca_name\")"
	left=yes
}
if scutil --proxy 2>/dev/null | grep -q "Port : $port\$"; then
	say "⚠ macOS still sends traffic to port $port: System Settings → Network → (your network) → Details → Proxies"
	left=yes
fi
[ -d "$data" ] && [ "$purge" = yes ] && {
	say "⚠ $data is still there"
	left=yes
}
if [ "$left" = no ]; then
	say "mock is gone from this Mac."
fi
say "If install.sh added ~/.local/bin to your PATH, that line in ~/.zshrc is harmless; delete it if nothing else uses that folder."
say "If you imported mock's certificate into Firefox, remove it in Firefox's certificate settings."
