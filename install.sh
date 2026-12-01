#!/bin/sh
# better-wa-cli installer.
#
#   curl -fsSL https://github.com/TheVilfer/better-wa-cli/releases/latest/download/install.sh | sh
#
# Downloads the release archive for this OS and CPU, checks its SHA-256 against
# the release's SHA256SUMS, and puts `wacli` into ~/.local/bin. No sudo.
#
#   BWA_VERSION=0.1.0      install that version instead of the latest
#   BWA_INSTALL_DIR=/path  install there instead of ~/.local/bin
set -eu

REPO="TheVilfer/better-wa-cli"
VERSION="${BWA_VERSION:-}"
DIR="${BWA_INSTALL_DIR:-$HOME/.local/bin}"

fail() {
	echo "install.sh: $*" >&2
	exit 1
}

case "$(uname -s)" in
Darwin) os=darwin ;;
Linux) os=linux ;;
*) fail "unsupported OS $(uname -s): build from source, see https://github.com/$REPO#install" ;;
esac
case "$(uname -m)" in
arm64 | aarch64) arch=arm64 ;;
x86_64 | amd64) arch=amd64 ;;
*) fail "unsupported CPU $(uname -m): build from source, see https://github.com/$REPO#install" ;;
esac

if [ -n "$VERSION" ]; then
	base="https://github.com/$REPO/releases/download/bwa-v$VERSION"
else
	base="https://github.com/$REPO/releases/latest/download"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	fail "need sha256sum or shasum to check the download"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

fetch() { curl -fsSL --proto '=https' --tlsv1.2 --retry 3 "$1" -o "$2"; }

fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || fail "could not download $base/SHA256SUMS"
line=$(grep "  better-wa-cli_[0-9.]*_${os}_${arch}\.tar\.gz\$" "$tmp/SHA256SUMS" || true)
[ -n "$line" ] || fail "no build for $os/$arch in this release"
want=${line%% *}
file=${line##* }

fetch "$base/$file" "$tmp/$file" || fail "could not download $base/$file"
got=$(sha256 "$tmp/$file")
[ "$got" = "$want" ] || fail "checksum mismatch for $file: expected $want, got $got"

mkdir -p "$tmp/x"
tar -xzf "$tmp/$file" -C "$tmp/x" wacli
chmod 0755 "$tmp/x/wacli"
mkdir -p "$DIR"
# mv replaces a symlink at the target instead of writing through it.
cp "$tmp/x/wacli" "$DIR/.wacli.new"
mv -f "$DIR/.wacli.new" "$DIR/wacli"

echo "Installed $("$DIR/wacli" --version) to $DIR/wacli"
case ":$PATH:" in
*":$DIR:"*) ;;
*) echo "Add $DIR to your PATH, e.g.: echo 'export PATH=\"$DIR:\$PATH\"' >> ~/.zshrc" ;;
esac
first=$(command -v wacli 2>/dev/null || true)
if [ -n "$first" ] && [ "$first" != "$DIR/wacli" ]; then
	echo "Note: $first comes first in your PATH; remove it (e.g. brew uninstall wacli) to use this one."
fi
echo "Next: wacli onboard"
