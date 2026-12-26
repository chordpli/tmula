#!/bin/sh
# Installs tmula: downloads the single binary of a release. Where there is none for this
# computer it is built instead, which needs Go and nothing else.
#
#   curl -fsSL https://raw.githubusercontent.com/chordpli/tmula/main/install.sh | sh
#
#   TMULA_VERSION      the release to install, like v0.1.0 (default: the latest)
#   TMULA_INSTALL_DIR  where to put it (default: ~/.local/bin)
#   TMULA_SOURCE       build the source in this directory instead of downloading
set -eu

REPO="chordpli/tmula"
DIR="${TMULA_INSTALL_DIR:-$HOME/.local/bin}"
WANT="${TMULA_VERSION:-}"

say() { printf '%s\n' "$*"; }
die() { printf 'tmula: %s\n' "$*" >&2; exit 1; }

command -v curl >/dev/null 2>&1 || die "this needs curl"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) os="" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) arch="" ;;
esac

sums() { if command -v sha256sum >/dev/null 2>&1; then sha256sum -c -; else shasum -a 256 -c -; fi; }

# download fetches the binary of the release $1 and compares it with the published sum.
download() {
  [ -n "$os" ] && [ -n "$arch" ] || return 1
  file="tmula_${os}_${arch}"
  from="https://github.com/$REPO/releases/download/$1"
  curl -fsSL -o "$work/$file" "$from/$file" 2>/dev/null || return 1
  curl -fsSL -o "$work/checksums.txt" "$from/checksums.txt" 2>/dev/null || die "release $1 has no checksums, so the download cannot be trusted"
  sum="$(grep " $file\$" "$work/checksums.txt")" || die "release $1 has no checksum for $file, so the download cannot be trusted"
  (cd "$work" && printf '%s\n' "$sum" | sums) >/dev/null 2>&1 || die "the download of tmula $1 is damaged, please try again"
  mv "$work/$file" "$work/tmula"
}

need_go() {
  command -v go >/dev/null 2>&1 || die "$1, and building it needs Go (https://go.dev/dl)"
  say "$1. Building it with Go, which takes a minute..."
}

if [ -n "${TMULA_SOURCE:-}" ]; then
  need_go "Using the source in $TMULA_SOURCE"
  (cd "$TMULA_SOURCE" && go build -o "$work/tmula" ./server/cmd/tmula) || die "the build failed"
else
  tag="$WANT"
  if [ -z "$tag" ]; then
    tag="$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" 2>/dev/null | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)" || true
  fi
  if [ -z "$tag" ] || ! download "$tag"; then
    need_go "There is no ready-made ${tag:-release} for this computer ($(uname -s), $(uname -m))"
    # A version that was asked for is installed, or nothing is.
    GOBIN="$work" go install "github.com/$REPO/server/cmd/tmula@${tag:-latest}" ||
      die "could not build ${WANT:-it}. The releases are listed at https://github.com/$REPO/releases"
  fi
fi

mkdir -p "$DIR"
chmod +x "$work/tmula"
mv "$work/tmula" "$DIR/tmula"
say "Installed $("$DIR/tmula" --version) in $DIR"

run=tmula
case ":$PATH:" in
  *":$DIR:"*) ;;
  *)
    run="$DIR/tmula"
    say ""
    say "To call it as \"tmula\", add this line to your shell profile:"
    say "  export PATH=\"$DIR:\$PATH\""
    ;;
esac
say ""
say "See what it does, on a small shop with planted faults:"
say "  $run demo"
say "Then with an access log of your own:"
say "  $run access.log --target http://localhost:3000"
