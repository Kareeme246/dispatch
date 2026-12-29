#!/bin/sh
set -eu

agent="$1"
base_image="$2"
template_name="$3"

case "$agent" in
  claude|codex|agy) ;;
  *) echo "tart-image: unknown agent $agent" >&2; exit 2 ;;
esac

tmp_vm="dispatch-tart-build-${agent}-$$"
vm_pid=""

cleanup() {
  if [ -n "$vm_pid" ]; then
    tart stop "$tmp_vm" >/dev/null 2>&1 || true
    kill "$vm_pid" >/dev/null 2>&1 || true
  fi
  tart delete "$tmp_vm" >/dev/null 2>&1 || true
}
trap cleanup EXIT

tart clone "$base_image" "$tmp_vm"
tart set "$tmp_vm" --cpu 4 --memory 8192
tart run --no-graphics "$tmp_vm" >/dev/null 2>&1 &
vm_pid=$!

ready=0
attempt=0
while [ "$attempt" -lt 120 ]; do
  if tart exec "$tmp_vm" true >/dev/null 2>&1; then
    ready=1
    break
  fi
  attempt=$((attempt + 1))
  sleep 2
done

if [ "$ready" -ne 1 ]; then
  echo "tart-image: VM $tmp_vm did not respond to tart exec" >&2
  exit 1
fi

tart exec -i "$tmp_vm" sh -s "$agent" <<'EOF'
set -eu
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
agent="$1"

for spec in gh:gh node:node jq:jq ripgrep:rg python3:python3; do
  pkg="${spec%%:*}"
  bin="${spec#*:}"
  if ! command -v "$bin" >/dev/null 2>&1; then
    if ! command -v brew >/dev/null 2>&1; then
      echo "tart-image: missing required tool $bin and brew is not installed" >&2
      exit 1
    fi
    HOMEBREW_NO_AUTO_UPDATE=1 brew install "$pkg"
  fi
done

if ! command -v "$agent" >/dev/null 2>&1; then
  case "$agent" in
    claude) npm install -g @anthropic-ai/claude-code@latest ;;
    codex) npm install -g @openai/codex@latest ;;
    agy)
      work="$(mktemp -d)"
      curl -fsSL https://antigravity.google/cli/install.sh -o "$work/agy.sh"
      HOME="$work" bash "$work/agy.sh" --dir "$work/bin"
      sudo install -m 0755 "$work/bin/agy" /usr/local/bin/agy
      rm -rf "$work"
      ;;
  esac
fi

npm install -g gh-axi@latest

work="$(mktemp -d)"
release="$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/kunchenguid/no-mistakes/releases/latest)"
version="${release##*/}"
archive="no-mistakes-${version}-darwin-arm64.tar.gz"
base="https://github.com/kunchenguid/no-mistakes/releases/download/${version}"
curl -fsSL "$base/$archive" -o "$work/$archive"
curl -fsSL "$base/checksums.txt" -o "$work/checksums.txt"
(cd "$work" && grep " [*]\{0,1\}$archive\$" checksums.txt | shasum -a 256 -c -)
mkdir "$work/no-mistakes"
tar -xzf "$work/$archive" -C "$work/no-mistakes"
sudo install -m 0755 "$(find "$work/no-mistakes" -type f -name no-mistakes | head -n 1)" /usr/local/bin/no-mistakes

mkdir "$work/home"
for skill in gh-axi no-mistakes; do
  HOME="$work/home" npx -y skills add "kunchenguid/$skill" --skill "$skill" -g -y --copy
done
sudo rm -rf /usr/local/share/dispatch
for dir in .agents .claude .codex .gemini/config; do
  sudo mkdir -p "/usr/local/share/dispatch/home/$dir"
  sudo cp -R "$work/home/.agents/skills" "/usr/local/share/dispatch/home/$dir/skills"
done
sudo chmod -R a+rX /usr/local/share/dispatch
rm -rf "$work"
EOF

tart stop "$tmp_vm"
wait "$vm_pid" >/dev/null 2>&1 || true
vm_pid=""

tart delete "$template_name" >/dev/null 2>&1 || true
tart rename "$tmp_vm" "$template_name"
trap - EXIT
