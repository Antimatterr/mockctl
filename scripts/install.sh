#!/bin/sh
# Installs mock (mockctl) from a release archive, then sets it up.
#
#   sh install.sh [mockctl-vX.Y.Z-darwin-universal.tar.gz] [--no-setup]
#
# Without a file, the newest mockctl-*-darwin-universal.tar.gz in this folder
# or ~/Downloads is used. mock goes in ~/.local/bin (MOCKCTL_BIN_DIR to change).
# A first install runs `mock setup`; an update restarts mock's background
# service with the new version. --no-setup only installs the program.
set -eu

bin_dir=${MOCKCTL_BIN_DIR:-"$HOME/.local/bin"}
setup=yes
archive=
for arg in "$@"; do
	case $arg in
	--no-setup) setup=no ;;
	-h | --help)
		sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'
		exit 0
		;;
	-*)
		echo "install: unknown option $arg (see --help)" >&2
		exit 2
		;;
	*) archive=$arg ;;
	esac
done

say() { printf '%s\n' "$*"; }
fail() {
	printf 'install: %s\n' "$*" >&2
	exit 1
}

[ "$(uname -s)" = Darwin ] || fail "mock runs on macOS only"

if [ -z "$archive" ]; then
	archive=$(ls -t ./mockctl-*-darwin-universal.tar.gz "$HOME"/Downloads/mockctl-*-darwin-universal.tar.gz 2>/dev/null | head -n 1 || true)
	[ -n "$archive" ] || fail "no mockctl-*-darwin-universal.tar.gz here or in ~/Downloads: give its path, sh install.sh <file>"
fi
[ -f "$archive" ] || fail "no such file: $archive"
say "Installing mock from $archive"

# The release's checksums.txt, when it sits next to the archive, must match it.
name=$(basename "$archive")
sums="$(dirname "$archive")/checksums.txt"
if [ -f "$sums" ] && grep -q " $name\$" "$sums"; then
	want=$(grep " $name\$" "$sums" | cut -d' ' -f1)
	got=$(shasum -a 256 "$archive" | cut -d' ' -f1)
	[ "$want" = "$got" ] || fail "$name does not match checksums.txt: the download may be incomplete, so download it again"
	say "  checksum matches checksums.txt"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
tar -xzf "$archive" -C "$tmp" mock 2>/dev/null || fail "$archive is not a mockctl release archive"
# Downloaded through a browser, macOS would refuse to run it ("developer cannot be verified").
xattr -d com.apple.quarantine "$tmp/mock" 2>/dev/null || true
version=$("$tmp/mock" --version 2>/dev/null) || fail "the mock in $archive does not run on this Mac"

mkdir -p "$bin_dir"
mv -f "$tmp/mock" "$bin_dir/mock" # a rename: safe while an older mock is running
ln -sf mock "$bin_dir/gomock"
say "  $version installed as $bin_dir/mock (and gomock, which lists every command)"

# Make sure the shell finds it.
case ":$PATH:" in
*":$bin_dir:"*) ;;
*)
	rc="$HOME/.zshrc"
	case ${SHELL:-} in */bash) rc="$HOME/.bash_profile" ;; esac
	line="export PATH=\"$bin_dir:\$PATH\""
	if ! grep -qsF "$line" "$rc"; then
		printf '\n%s\n' "$line" >>"$rc"
		say "  added $bin_dir to your PATH in $rc: new Terminal windows find mock"
	fi
	PATH="$bin_dir:$PATH"
	;;
esac

if [ "$setup" = no ]; then
	say "Done. Set it up with: mock setup"
	exit 0
fi

# Setup asks questions: read the answers from the terminal even if this script's input is not one.
run() {
	if [ -t 0 ]; then
		"$@"
	elif (exec </dev/tty) 2>/dev/null; then
		"$@" </dev/tty
	else
		say "No terminal to ask questions in: run \`$*\` yourself."
		exit 0
	fi
}

say ""
if [ -f "$HOME/Library/LaunchAgents/com.mockctl.serve.plist" ] || [ -d "$HOME/.mockctl/state" ]; then
	say "Updating: restarting mock's background service with $version."
	say "If macOS asks whether mock may use its signing key, choose Always Allow."
	run "$bin_dir/mock" setup agent
else
	say "First install: \`mock setup\` asks how mock should receive traffic, then sets up each part."
	say "macOS will ask for your password (to trust mock's certificate) and whether mock may use its signing key (Always Allow)."
	run "$bin_dir/mock" setup
fi
say ""
say "Next: \`mock open\` opens the dashboard, \`mock status\` shows how mock is doing, \`gomock\` lists every command."
