set -euo pipefail
test "$(id -u)" = 0
. /etc/os-release
test "$ID" = debian
grep -qi WSL2 /proc/sys/kernel/osrelease
exec 9>/run/cage-gpu-setup.lock
flock 9
state=/etc/cage-gpu
if test "${1:-}" = new && ! test -e "$state"; then
  install -d -m 0755 "$state"
  printf 'cage-gpu-v1\n' >"$state/owner"
fi
test -f "$state/owner" && test "$(cat "$state/owner")" = cage-gpu-v1 || exit 42
test -c /dev/kvm && test -c /dev/dxg
if ! test -f "$state/packages" || ! command -v git >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get -o Acquire::Retries=2 update
  apt-get -o DPkg::Lock::Timeout=60 -y --no-install-recommends install \
    ca-certificates curl git iproute2 mesa-utils openssh-client ovmf python3 \
    qemu-system-x86 qemu-system-gui qemu-utils qemu-block-extra rsync xauth xvfb xz-utils
  touch "$state/packages"
fi
if ! id cagegpu >/dev/null 2>&1; then
  useradd --create-home --shell /bin/bash cagegpu
fi
chmod 0700 /home/cagegpu
# WSL exposes the device by numeric group; its Debian group name may differ from kvm.
device_gid=$(stat -c %g /dev/kvm)
device_group=$(getent group "$device_gid" | cut -d: -f1 || true)
if test -z "$device_group"; then
  device_group=cagegpu-kvm
  groupadd -g "$device_gid" "$device_group"
fi
if test "$device_gid" != 0; then
  usermod -aG "$device_group" cagegpu
fi
runuser -u cagegpu -- test -r /dev/kvm
runuser -u cagegpu -- test -w /dev/kvm
runuser -u cagegpu -- test -r /dev/dxg
runuser -u cagegpu -- test -w /dev/dxg
install -d -m 0755 /usr/local/lib/cage-gpu
if test -n "${2:-}" && test -n "${3:-}" && test -n "${4:-}"; then
  temporary=$(mktemp "$state/.windows-paths.XXXXXX")
  trap 'rm -f "$temporary"' EXIT
  for windows_path in "$2" "$3" "$4"; do
    wslpath -a -u "$windows_path"
  done >"$temporary"
  chmod 0644 "$temporary"
  mv -fT "$temporary" "$state/windows-paths"
fi
