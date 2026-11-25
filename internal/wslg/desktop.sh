set -euo pipefail
test "$(id -un)" = cagedesktop
test -r /etc/cage-wslg && test "$(cat /etc/cage-wslg)" = cage-wslg-v1 || {
  echo '找不到 Cage-WSLg 专用配置。' >&2
  exit 1
}
if awk -F ' - ' '$2 ~ /^drvfs / || $2 ~ /^9p .*aname=drvfs/ { found=1 } END { exit !found }' /proc/self/mountinfo; then
  echo 'Cage-WSLg 检测到 Windows 盘挂载，已停止启动。' >&2
  exit 1
fi
if ! test -c /dev/dxg || ! test -S /mnt/wslg/.X11-unix/X0 || ! test -x /usr/bin/glxinfo; then
  echo 'Cage-WSLg 缺少虚拟 GPU、WSLg X11 套接字或 Mesa 探测工具。' >&2
  exit 1
fi
export DISPLAY=:0 PULSE_SERVER=unix:/mnt/wslg/PulseServer
# Mesa can default to llvmpipe on WSLg even with the D3D12 driver installed.
export GALLIUM_DRIVER=d3d12
graphics=$(LC_ALL=C timeout 8 /usr/bin/glxinfo -B 2>/dev/null) || {
  echo 'WSLg 无法创建 OpenGL 上下文，请检查 Windows 显卡驱动和 WSLg。' >&2
  exit 1
}
renderer=$(sed -n 's/^OpenGL renderer string: //p' <<<"$graphics")
if ! grep -q '^direct rendering: Yes$' <<<"$graphics" || ! grep -q '^[[:blank:]]*Accelerated: yes$' <<<"$graphics" ||
    ! grep -qi 'D3D12' <<<"$renderer" ||
    grep -Eqi 'llvmpipe|softpipe|swiftshader|lavapipe|software rasterizer|basic render|\bwarp\b' <<<"$renderer"; then
  printf 'WSLg 未使用 D3D12 硬件渲染：%s\n' "${renderer:-未获取渲染器}" >&2
  exit 1
fi
printf 'WSLg OpenGL renderer: %s\n' "$renderer"
printf 'Claude Desktop version: %s\n' "$(dpkg-query -W -f='${Version}' claude-desktop)"
if [ "$1" = status ]; then exit 0; fi
test "$1" = open
cd "$HOME"
# WSLg's shared runtime directory is writable by other users. Give D-Bus and
# the keyring a private runtime directory while keeping the WSLg display socket.
XDG_RUNTIME_DIR=$(mktemp -d /tmp/cage-wslg-runtime.XXXXXXXX)
export XDG_RUNTIME_DIR
trap 'rm -rf -- "$XDG_RUNTIME_DIR"' EXIT
if [ -S /mnt/wslg/runtime-dir/wayland-0 ]; then
  export WAYLAND_DISPLAY=/mnt/wslg/runtime-dir/wayland-0
fi
# Use the local Chromium installation for the Claude OAuth callback. Keep the
# auth browser and keyring inside the same WSL user session as the app.
mkdir -p -- "${XDG_CONFIG_HOME:-$HOME/.config}"
xdg-mime default chromium.desktop x-scheme-handler/http x-scheme-handler/https
dbus-run-session -- /bin/bash -ec '
  gnome-keyring-daemon --start --components=secrets >/dev/null
  exec /usr/bin/claude-desktop --ozone-platform=x11 --use-gl=angle --use-angle=gl --password-store=gnome-libsecret
'
