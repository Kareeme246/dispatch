#!/bin/sh
set -eu

agent="$1"

as_root() {
  if [ "$(id -u)" = 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

export DEBIAN_FRONTEND=noninteractive
as_root apt-get update
as_root apt-get install -y --no-install-recommends \
  build-essential ca-certificates curl git jq less procps python3 ripgrep unzip

if ! command -v gh >/dev/null 2>&1; then
  curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg -o "$work/gh.gpg"
  as_root install -m 0644 "$work/gh.gpg" /usr/share/keyrings/githubcli-archive-keyring.gpg
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" >"$work/gh.list"
  as_root install -m 0644 "$work/gh.list" /etc/apt/sources.list.d/github-cli.list
  as_root apt-get update
  as_root apt-get install -y --no-install-recommends gh
fi

case "$agent" in
  claude) as_root npm install -g @anthropic-ai/claude-code@latest ;;
  codex) as_root npm install -g @openai/codex@latest ;;
  agy)
    curl -fsSL https://antigravity.google/cli/install.sh -o "$work/agy.sh"
    HOME="$work" bash "$work/agy.sh" --dir "$work/bin"
    as_root install -m 0755 "$work/bin/agy" /usr/local/bin/agy
    ;;
  *) echo "install: unknown agent $agent" >&2; exit 2 ;;
esac

as_root npm install -g gh-axi@latest

arch="$(dpkg --print-architecture)"
release="$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/kunchenguid/no-mistakes/releases/latest)"
version="${release##*/}"
archive="no-mistakes-$version-linux-$arch.tar.gz"
base="https://github.com/kunchenguid/no-mistakes/releases/download/$version"
curl -fsSL "$base/$archive" -o "$work/$archive"
curl -fsSL "$base/checksums.txt" -o "$work/checksums.txt"
(cd "$work" && grep " [*]\{0,1\}$archive\$" checksums.txt | sha256sum -c -)
mkdir "$work/no-mistakes"
tar -xzf "$work/$archive" -C "$work/no-mistakes"
as_root install -m 0755 "$(find "$work/no-mistakes" -type f -name no-mistakes | head -n 1)" /usr/local/bin/no-mistakes

mkdir "$work/home"
for skill in gh-axi no-mistakes; do
  HOME="$work/home" npx -y skills add "kunchenguid/$skill" --skill "$skill" -g -y --copy
done
as_root rm -rf /usr/local/share/dispatch
for dir in .agents .claude .codex .gemini/config; do
  as_root mkdir -p "/usr/local/share/dispatch/home/$dir"
  as_root cp -R "$work/home/.agents/skills" "/usr/local/share/dispatch/home/$dir/skills"
done
as_root chown -R root:root /usr/local/share/dispatch
as_root chmod -R a+rX /usr/local/share/dispatch
as_root apt-get clean

git --version
gh --version
"$agent" --version
