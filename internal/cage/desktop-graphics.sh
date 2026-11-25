# Installed by Cage as a root-owned shell include for both Desktop sessions.
cage_desktop_virgl=0
cage_vnc_graphics=()
cage_electron_graphics=()
if [[ $cage_desktop_virgl == 1 ]]; then
  cage_render_node=/dev/dri/renderD128
  if ! [[ -c $cage_render_node && -r $cage_render_node && -w $cage_render_node ]]; then
    echo 'VirGL 无法打开客机的 /dev/dri/renderD128；请检查环境组件和工作账户的设备权限。' >&2
    return 1
  fi
  cage_vnc_graphics=(-rendernode "$cage_render_node")
  cage_electron_graphics=(--use-gl=angle --use-angle=gl --enable-zero-copy)
fi

cage_check_desktop_graphics() {
  [[ $cage_desktop_virgl == 1 ]] || return 0
  local info renderer
  if ! info=$(LC_ALL=C timeout 5 /usr/bin/glxinfo -B 2>/dev/null); then
    echo 'VirGL 无法在 Desktop 的 X11 画面创建 OpenGL 上下文；请检查 Mesa 和 TigerVNC DRI3。' >&2
    return 1
  fi
  renderer=$(sed -n 's/^OpenGL renderer string: //p' <<<"$info")
  if ! grep -q '^direct rendering: Yes$' <<<"$info" ||
     ! grep -qi 'virgl' <<<"$renderer" ||
     grep -Eqi 'llvmpipe|softpipe|swiftshader|lavapipe|software rasterizer' <<<"$renderer"; then
    echo 'Desktop 的 X11 画面未通过 VirGL 硬件渲染检查；请检查宿主 GPU 和客机驱动。' >&2
    return 1
  fi
  printf '%s\n' "$renderer" > "$XDG_RUNTIME_DIR/virgl-renderer"
}
