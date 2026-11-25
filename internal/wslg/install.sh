set -euo pipefail
test "$(id -u)" = 0
test -r /etc/cage-wslg && test "$(cat /etc/cage-wslg)" = cage-wslg-v1 || {
  echo '同名 WSL 发行版不属于 Cage-WSLg，未安装任何软件。' >&2
  exit 1
}
exec 9>/run/cage-wslg-install.lock
flock -n 9 || { echo 'Cage-WSLg 正在安装，请稍后重试。' >&2; exit 1; }
if pgrep -u cagedesktop -x claude-desktop >/dev/null; then
  echo '请先关闭 WSLg 的 Claude Desktop，再执行更新。' >&2
  exit 1
fi
apt_get() {
  DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=60 "$@" </dev/null
}
cage_curl_download() {
  shift
  curl "$@"
}
apt_get update
apt_get install -y --no-install-recommends ca-certificates curl gnupg libglib2.0-bin \
  libgl1-mesa-dri libegl1 mesa-utils dbus-x11 gnome-keyring chromium xdg-utils fonts-noto-core
cage_configure_desktop_apt
apt_get update
apt_get install -y --no-install-recommends claude-desktop
test "$(dpkg-query -W -f='${Status}' claude-desktop)" = 'install ok installed'
