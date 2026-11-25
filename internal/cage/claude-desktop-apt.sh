cage_desktop_as_root() {
  if [ "$(id -u)" = 0 ]; then "$@"; else sudo "$@"; fi
}

cage_configure_desktop_apt() (
  set -euo pipefail
  temporary=$(mktemp -d)
  trap 'rm -rf "$temporary"' EXIT
  printf '正在验证 Anthropic 安装源…\n'
  cage_curl_download "$temporary/key.asc" --proto '=https' --proto-redir '=https' -fSL --connect-timeout 15 https://downloads.claude.ai/claude-desktop/key.asc -o "$temporary/key.asc"
  fingerprint=$(gpg --batch --show-keys --with-colons "$temporary/key.asc" | awk -F: '$1 == "pub" {primary=1} $1 == "fpr" && primary {print $10; primary=0}')
  test "$fingerprint" = 31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE || { echo 'Anthropic signing key did not match; installation stopped.' >&2; exit 1; }
  cage_desktop_as_root install -m 0644 "$temporary/key.asc" /usr/share/keyrings/claude-desktop-archive-keyring.asc
  printf '%s\n' 'deb [arch=amd64,arm64 signed-by=/usr/share/keyrings/claude-desktop-archive-keyring.asc] https://downloads.claude.ai/claude-desktop/apt/stable stable main' | cage_desktop_as_root tee /etc/apt/sources.list.d/claude-desktop.list >/dev/null
)
