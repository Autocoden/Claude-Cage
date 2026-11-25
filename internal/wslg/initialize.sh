set -euo pipefail
umask 022
test "$(id -u)" = 0
. /etc/os-release
if [ "$ID" != debian ] || ! grep -qi 'WSL2' /proc/sys/kernel/osrelease; then
  echo 'Cage-WSLg 需要独立的 Debian WSL2。' >&2
  exit 1
fi
if getent passwd cagedesktop >/dev/null || test -e /etc/cage-wslg; then
  echo '发现已有的 Cage-WSLg 账户或状态，未覆盖。' >&2
  exit 1
fi
useradd --create-home --shell /bin/bash cagedesktop
chmod 0700 /home/cagedesktop
cat >/etc/wsl.conf <<'CONFIG'
[automount]
enabled=false
mountFsTab=false

[interop]
enabled=false
appendWindowsPath=false

[user]
default=cagedesktop
CONFIG
printf 'cage-wslg-v1\n' >/etc/cage-wslg
