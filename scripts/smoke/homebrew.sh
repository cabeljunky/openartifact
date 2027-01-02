#!/usr/bin/env bash
# SPDX-FileCopyrightText: The OpenArtifact Authors
#
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# homebrew: a proxy repository of Homebrew's package index and bottles, and a hosted
# repository of bottles (group repositories do not exist for this format).
# Hosted: `brew bottle` of a tiny formula, curl upload, `brew install` from a tap that
# names the repository, which is private. Proxy: `brew install` of a small formula
# takes its bottle from the proxy only, and the index is fetched through the proxy
# by hand as well, because brew falls back to formulae.brew.sh on its own.
# The publish phase is the first install (it fills the proxy cache), the install
# phase a second one in a fresh Homebrew cache.
# The proxy repository is public: brew sends no credentials for the index.
# Image: HOMEBREW_IMAGE (default ghcr.io/homebrew/brew:latest).
# Needs Internet access for the server (formulae.brew.sh, ghcr.io).
# Usage: OA_TOKEN=... scripts/smoke/homebrew.sh [URL]
# shellcheck source=lib.sh
. "$(dirname "$0")/lib.sh"
SMOKE_REPO_BODY='{"repo_type":"proxy","public":true}'
SMOKE_SHELL=bash
smoke_init homebrew ghcr.io/homebrew/brew:latest "$@"
if [ "$SMOKE_MODE" = install ]; then
	smoke_require_repo "$SMOKE_REPO-hosted"
else
	smoke_create_repo "$SMOKE_REPO-hosted" homebrew
fi

smoke_run "$(cat <<'SCRIPT'
set -eu
export HOMEBREW_NO_ANALYTICS=1 HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_ENV_HINTS=1
export HOMEBREW_API_DOMAIN="$OA_URL/repos/$REPO/api"
export HOMEBREW_ARTIFACT_DOMAIN="$OA_URL/repos/$REPO" HOMEBREW_ARTIFACT_DOMAIN_NO_FALLBACK=1
export HOMEBREW_DOCKER_REGISTRY_TOKEN="$OA_TOKEN"
brew --version
tag=x86_64_linux
[ "$(uname -m)" != aarch64 ] || tag=arm64_linux
curl -fsS -o /tmp/index.json "$HOMEBREW_API_DOMAIN/internal/packages.$tag.jws.json"
grep -q '"signatures"' /tmp/index.json
install_hello() { # install_hello CACHE: install from an empty Homebrew cache
  HOMEBREW_CACHE="$1" brew install hello
  "$(brew --prefix)/bin/hello" | grep -q 'Hello, world'
  brew uninstall hello
}
[ "$SMOKE_MODE" = install ] || install_hello /tmp/cache1
[ "$SMOKE_MODE" = publish ] || install_hello /tmp/cache2

# hosted: the variables of the proxy do not apply to the bottles of a tap
unset HOMEBREW_API_DOMAIN HOMEBREW_ARTIFACT_DOMAIN HOMEBREW_ARTIFACT_DOMAIN_NO_FALLBACK HOMEBREW_DOCKER_REGISTRY_TOKEN
base="$OA_URL/repos/$REPO-hosted/bottles"
file="$PKG-$VERSION.$tag.bottle.tar.gz"
mkdir -p "/tmp/src/$PKG-$VERSION" && cd /tmp/src
printf '#!/bin/sh\necho "%s"\n' "$PKG" > "$PKG-$VERSION/$PKG"
chmod +x "$PKG-$VERSION/$PKG"
tar -czf "$PKG-$VERSION.tar.gz" "$PKG-$VERSION"
new_tap() { # new_tap BOTTLE_BLOCK: the tap smoke/tap with the formula
  brew untap smoke/tap 2>/dev/null || true
  rm -rf /tmp/tap && mkdir -p /tmp/tap/Formula
  cat > "/tmp/tap/Formula/$PKG.rb" <<EOF
class ${PKG^} < Formula
  desc "Smoke test"
  homepage "https://example.com/"
  url "file:///tmp/src/$PKG-$VERSION.tar.gz"
  sha256 "$(sha256sum "/tmp/src/$PKG-$VERSION.tar.gz" | cut -d' ' -f1)"
  license "MIT"
$1
  def install
    bin.install "$PKG"
  end
end
EOF
  git -C /tmp/tap init -q
  git -C /tmp/tap add .
  git -C /tmp/tap -c user.name=smoke -c user.email=smoke@example.com commit -qm formula
  brew tap smoke/tap /tmp/tap
  brew trust smoke/tap
}
[ "$SMOKE_MODE" = install ] || {
  new_tap ""
  brew install --build-bottle "smoke/tap/$PKG"
  brew bottle --json --no-rebuild --root-url="$base" "smoke/tap/$PKG"
  curl -fsS -u "smoke:$OA_TOKEN" -T "$PKG--$VERSION.$tag.bottle.tar.gz" "$base/" >/dev/null
  brew uninstall "$PKG"
}
[ "$SMOKE_MODE" = publish ] || {
  hp="${OA_URL#*://}"; hp="${hp%%/*}"
  printf 'machine %s login smoke password %s\n' "${hp%:*}" "$OA_TOKEN" > ~/.netrc
  chmod 600 ~/.netrc
  echo netrc > /tmp/curlrc
  export HOMEBREW_CURLRC=/tmp/curlrc
  sum="$(curl -fsS --netrc "$base/$file" | sha256sum | cut -d' ' -f1)"
  new_tap "  bottle do
    root_url \"$base\"
    sha256 cellar: :any_skip_relocation, $tag: \"$sum\"
  end"
  # --force-bottle: never fall back to the source, which would hide a failed download
  HOMEBREW_CACHE=/tmp/cache3 brew install --force-bottle "smoke/tap/$PKG"
  "$(brew --prefix)/bin/$PKG" | grep -qx "$PKG"
}
SCRIPT
)"
