package wslg

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sylvinus/agent-vm/internal/host"
)

//go:embed workbench.sh
var workbenchSetup string

const (
	WorkbenchDistro = "Cage-GPU"
	WorkbenchUser   = "cagegpu"
	WorkbenchConfig = "/home/cagegpu/.claude-cage/config.json"
	workbenchBin    = "/usr/local/lib/cage-gpu/cage"
)

// Workbench is the dedicated WSL2 host for Windows-installed GPU workbenches.
type Workbench struct {
	WSL, Bundle, Storage string
}

func (w Workbench) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, w.WSL, args...)
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	host.HideCommandWindow(cmd)
	return cmd
}

func (w Workbench) inDistro(ctx context.Context, user string, args ...string) *exec.Cmd {
	return w.command(ctx, append([]string{"--distribution", WorkbenchDistro, "--user", user, "--cd", "/", "--exec"}, args...)...)
}

func (w Workbench) Registered(ctx context.Context) (bool, error) {
	data, err := w.command(ctx, "--list", "--quiet").Output()
	if err != nil && w.command(ctx, "--version").Run() != nil {
		return false, fmt.Errorf("Cage GPU 需要新版 WSL2 和 WSLg。请在管理员终端运行 wsl --install --no-distribution，再重启并打开 Cage")
	}
	return containsDistro(data, WorkbenchDistro), nil
}

// Prepare registers an owned distro, installs QEMU dependencies and synchronizes the bundled programs.
func (w Workbench) Prepare(ctx context.Context) error {
	registered, err := w.Registered(ctx)
	if err != nil {
		return err
	}
	mode := "resume"
	if !registered {
		if err := os.MkdirAll(filepath.Dir(w.Storage), 0700); err != nil {
			return err
		}
		cmd := w.command(ctx, "--install", "--distribution", "Debian", "--name", WorkbenchDistro,
			"--location", w.Storage, "--version", "2", "--no-launch", "--web-download")
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("无法从 WSL 官方源安装 Cage GPU 的 Debian 发行版：%w", err)
		}
		mode = "new"
	}
	cmd := w.inDistro(ctx, "root", "/bin/bash", "-s", "--", mode, os.Getenv("USERPROFILE"), w.Storage, filepath.Dir(filepath.Dir(w.Bundle)))
	cmd.Stdin = strings.NewReader(strings.ReplaceAll(workbenchSetup, "\r\n", "\n"))
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 42 {
			return fmt.Errorf("名为 Cage-GPU 的 WSL 发行版已存在，其身份不属于 Cage 安装器")
		}
		return fmt.Errorf("Cage GPU 准备失败。请检查 WSL 是否能联网，以及 /dev/kvm 和 /dev/dxg 是否可用：%w", err)
	}
	for _, name := range []string{"cage", "mihomo"} {
		if err := w.syncProgram(ctx, name); err != nil {
			return fmt.Errorf("无法更新 Cage GPU 组件 %s：%w", name, err)
		}
	}
	return nil
}

const installProgram = `set -eu
test "$(cat /etc/cage-gpu/owner)" = cage-gpu-v1
dir=/usr/local/lib/cage-gpu
file="$dir/$1"
case "$1" in cage|mihomo) ;; *) exit 2 ;; esac
tmp=$(mktemp "$dir/.payload.XXXXXX")
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
printf '%s  %s\n' "$2" "$tmp" | sha256sum --check --status
chmod 0755 "$tmp"
mv -fT "$tmp" "$file"`

func (w Workbench) syncProgram(ctx context.Context, name string) error {
	file, err := os.Open(filepath.Join(w.Bundle, name))
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	check := w.inDistro(ctx, "root", "/bin/bash", "-c", `printf '%s  /usr/local/lib/cage-gpu/%s\n' "$2" "$1" | sha256sum --check --status`, "cage-gpu", name, digest)
	if check.Run() == nil {
		return nil
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	cmd := w.inDistro(ctx, "root", "/bin/bash", "-c", installProgram, "cage-gpu", name, digest)
	cmd.Stdin = file
	return cmd.Run()
}

// Control asks the Linux workload owner to apply its own controller lifecycle rules.
func (w Workbench) Control(ctx context.Context, operation string, input io.Reader) ([]byte, error) {
	cmd := w.inDistro(ctx, WorkbenchUser, workbenchBin, "wsl-gpu-control", operation)
	cmd.Stdin = input
	return cmd.Output()
}

// Dial carries one HTTP connection through WSL's private process pipes. It does not publish a port on Windows.
func (w Workbench) Dial(ctx context.Context, port int) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	caller, bridge := net.Pipe()
	cmd := w.inDistro(context.Background(), WorkbenchUser, workbenchBin, "wsl-gpu-dial", strconv.Itoa(port))
	input, err := cmd.StdinPipe()
	if err != nil {
		caller.Close()
		bridge.Close()
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		input.Close()
		if output != nil {
			output.Close()
		}
		caller.Close()
		bridge.Close()
		return nil, err
	}
	go func() {
		_, _ = io.Copy(input, bridge)
		_ = input.Close()
	}()
	go func() {
		_, _ = io.Copy(bridge, output)
		_ = bridge.Close()
		_ = cmd.Wait()
	}()
	return caller, nil
}
