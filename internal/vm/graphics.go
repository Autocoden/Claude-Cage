package vm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// An explicit VirGL request must not silently become a CPU renderer. The
// driver also checks host/guest support; browser diagnostics measure fallback.
func CheckVirGLHost() error {
	_, err := virGLHostDisplay()
	return err
}

func virGLHostDisplay() (string, error) {
	if runtime.GOOS == "windows" {
		return "", errors.New("当前 Windows Cage 的 QEMU 运行时只提供二维显卡；VirGL 可由运行在 WSL2 中的 Linux Cage 后台提供")
	}
	if runtime.GOOS != "linux" {
		return "", errors.New("VirGL 需要 Linux QEMU 主机和 Linux 客机")
	}
	display, qemuDisplay := "egl-headless", "egl-headless"
	release, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	if strings.Contains(strings.ToLower(string(release)), "wsl2") {
		if !canOpenGraphicsDevice("/dev/dxg") || !canOpenGraphicsDevice("/dev/kvm") {
			return "", errors.New("WSL2 VirGL 需要 Cage 后台用户可读写 /dev/dxg 和 /dev/kvm")
		}
		display, qemuDisplay = qemu.WSLgVirGLDisplay, "sdl"
	} else if err := checkRenderNodeAccess(); err != nil {
		return "", err
	}
	arch := limatype.NewArch(runtime.GOARCH)
	exe, _, err := qemu.Exe(arch)
	if err != nil {
		return "", fmt.Errorf("VirGL 无法找到本机 QEMU：%w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := checkVirGLQEMU(ctx, exe, arch, qemuDisplay); err != nil {
		return "", err
	}
	if display == qemu.WSLgVirGLDisplay {
		if err := qemu.ProbeWSLgVirGL(ctx); err != nil {
			return "", fmt.Errorf("WSL2 VirGL 需要 Xvfb、xauth、Mesa 工具和 D3D12 硬件渲染：%w", err)
		}
	}
	return display, nil
}

func checkRenderNodeAccess() error {
	paths, _ := filepath.Glob("/dev/dri/renderD*")
	for _, path := range paths {
		if canOpenGraphicsDevice(path) {
			return nil
		}
	}
	return errors.New("VirGL 需要当前用户可读写的宿主 /dev/dri/renderD*；请检查 GPU 驱动和用户权限")
}

func canOpenGraphicsDevice(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func checkVirGLQEMU(ctx context.Context, exe string, arch limatype.Arch, requiredDisplay string) error {
	display, err := exec.CommandContext(ctx, exe, "-display", "help").CombinedOutput()
	if err != nil {
		return fmt.Errorf("VirGL 无法检查 QEMU 的显示后端：%w", err)
	}
	if !slices.Contains(strings.Fields(string(display)), requiredDisplay) {
		return fmt.Errorf("当前 QEMU 缺少 %s，请安装发行版提供的 QEMU OpenGL 图形组件", requiredDisplay)
	}
	device := "virtio-gpu-gl-pci"
	if arch == limatype.X8664 || arch == limatype.RISCV64 {
		device = "virtio-vga-gl"
	}
	if err := exec.CommandContext(ctx, exe, "-device", device+",help").Run(); err != nil {
		return fmt.Errorf("当前 QEMU 无法加载 VirGL 设备 %s；请检查 QEMU 图形组件和 virglrenderer：%w", device, err)
	}
	return nil
}
