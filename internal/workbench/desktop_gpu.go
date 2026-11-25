package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/sylvinus/agent-vm/internal/cage"
	"github.com/sylvinus/agent-vm/internal/host"
	"github.com/sylvinus/agent-vm/internal/remotehost"
	"github.com/sylvinus/agent-vm/internal/vm"
	"github.com/sylvinus/agent-vm/internal/wslg"
)

const gpuSetupTimeout = 20 * time.Minute

func windowsGPUDefault(exe, profile string) *wslg.Workbench {
	if runtime.GOOS != "windows" || os.Getenv("CAGE_WINDOWS_BACKEND") == "cpu" {
		return nil
	}
	bundle := filepath.Join(filepath.Dir(exe), "gpu")
	for _, name := range []string{"cage", "mihomo"} {
		st, err := os.Stat(filepath.Join(bundle, name))
		if err != nil || !st.Mode().IsRegular() {
			return nil
		}
	}
	localAppData := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(localAppData) {
		return nil
	}
	if os.Getenv("CAGE_WINDOWS_BACKEND") != "gpu" {
		home, err := os.UserHomeDir()
		if err != nil || !gpuInstallerEnabled() || !strings.EqualFold(profile, filepath.Join(home, ".claude-cage")) || !preferGPUForProfile(profile) {
			return nil
		}
	}
	return &wslg.Workbench{WSL: filepath.Join(os.Getenv("SystemRoot"), "System32", "wsl.exe"), Bundle: bundle,
		Storage: filepath.Join(localAppData, wslg.WorkbenchDistro, "Distro")}
}

func preferGPUForProfile(profile string) bool {
	if host.CheckPrivateFile(gpuPreference(profile)) == nil {
		return true
	}
	for _, name := range []string{"account.json", "environment.json", "environment-storage.json", "guest-profile.json", "state"} {
		if _, err := os.Lstat(filepath.Join(profile, name)); !os.IsNotExist(err) {
			return false
		}
	}
	// The launcher writes an empty imported host list on every fresh profile.
	// Only a real saved connection should retain the earlier routing.
	hosts, err := remotehost.NewStore(filepath.Join(profile, "desktop-entry")).List()
	return err == nil && len(hosts) == 0
}

func gpuPreference(profile string) string {
	return filepath.Join(profile, "desktop-entry", "windows-gpu-default")
}

func (d *desktopLocal) connectGPU(ctx context.Context) (*remotehost.Session, error) {
	setup, cancel := context.WithTimeout(ctx, gpuSetupTimeout)
	defer cancel()
	if err := d.gpu.Prepare(setup); err != nil {
		return nil, err
	}
	data, err := d.gpu.Control(setup, "start", nil)
	if err != nil {
		return nil, gpuControlError(err, "无法启动 Cage GPU 后台")
	}
	c, err := d.gpuClient(data)
	if err != nil {
		return nil, err
	}
	defer c.close()
	view, err := c.localControl(setup, "status", desktopLocalRequest{})
	if err != nil {
		return nil, err
	}
	session, err := d.localSession(ctx, setup, c, view)
	if err != nil {
		return nil, err
	}
	if err := host.CreatePrivateFile(gpuPreference(d.profile), nil); err != nil && !os.IsExist(err) {
		_ = session.Close()
		return nil, err
	}
	return session, nil
}

func gpuControlError(err error, message string) error {
	// wsl.exe also prints unrelated NAT and proxy warnings to stderr.
	return fmt.Errorf("%s。请检查 WSL2、嵌套 KVM 和 WSLg 硬件渲染：%w", message, err)
}

func (d *desktopLocal) gpuClient(data []byte) (*controllerClient, error) {
	var record controlFile
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, errors.New("Cage GPU 控制记录无效")
	}
	return desktopControllerClient(d.profile, record, d.gpu.Dial)
}

func (d *desktopLocal) openForDesktop(ctx context.Context) (*controllerClient, error) {
	if d.gpu == nil {
		return openController(d.profile)
	}
	data, err := d.gpu.Control(ctx, "record", nil)
	if err != nil {
		return nil, errControllerUnavailable
	}
	return d.gpuClient(data)
}

func (d *desktopLocal) gpuStatus(ctx context.Context) (DesktopLocalStatus, error) {
	status := DesktopLocalStatus{Available: true}
	ctx, cancel := context.WithTimeout(ctx, controllerVMRequestTimeout)
	defer cancel()
	registered, err := d.gpu.Registered(ctx)
	if err != nil || !registered {
		status.Known = err == nil
		return status, err
	}
	data, err := d.gpu.Control(ctx, "status", nil)
	if err != nil {
		return status, gpuControlError(err, "无法读取 Cage GPU 状态")
	}
	err = json.Unmarshal(data, &status)
	return status, err
}

type gpuReleaseRequest struct {
	Expected DesktopLocalStatus `json:"expected"`
	Stop     bool               `json:"stop"`
}

// WSLGPUControl is the private Linux side of the Windows desktop launcher.
func WSLGPUControl(ctx context.Context, operation string, input io.Reader, output io.Writer) error {
	if err := checkGPUWorkbench(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	d := NewDesktopLocalController(wslg.WorkbenchConfig, exe)
	profile := filepath.Dir(wslg.WorkbenchConfig)
	switch operation {
	case "status":
		status, err := d.Status(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(status)
	case "release":
		var request gpuReleaseRequest
		if err := json.NewDecoder(io.LimitReader(input, 4096)).Decode(&request); err != nil {
			return err
		}
		return d.Release(ctx, request.Expected, request.Stop)
	case "start":
		if err := vm.CheckVirGLHost(); err != nil {
			return err
		}
		session, err := d.Connect(ctx)
		if err != nil {
			return err
		}
		defer session.Close()
	case "record":
	default:
		return errors.New("无效的 Cage GPU 控制操作")
	}
	c, err := connectController(profile)
	if err != nil {
		return err
	}
	defer c.close()
	return json.NewEncoder(output).Encode(c.record)
}

// WSLGPUDial relays only the current private controller's loopback port.
func WSLGPUDial(ctx context.Context, port string, input io.Reader, output io.Writer) error {
	if err := checkGPUWorkbench(); err != nil {
		return err
	}
	c, err := openController(filepath.Dir(wslg.WorkbenchConfig))
	if err != nil {
		return err
	}
	defer c.close()
	if port != strconv.Itoa(c.record.Port) {
		return errors.New("Cage GPU 后台端口已改变")
	}
	dial := net.Dialer{Timeout: controllerRequestTimeout}
	conn, err := dial.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, input)
		_ = conn.Close()
	}()
	_, err = io.Copy(output, conn)
	return err
}

func checkGPUWorkbench() error {
	owner, err := os.ReadFile("/etc/cage-gpu/owner")
	if runtime.GOOS != "linux" || os.Getenv("HOME") != "/home/cagegpu" || err != nil || strings.TrimSpace(string(owner)) != "cage-gpu-v1" {
		return errors.New("仅 Cage GPU 的 WSL 后台支持此操作")
	}
	return nil
}

func isGPUWorkbenchProfile(profile string) bool {
	return profile == filepath.Dir(wslg.WorkbenchConfig) && checkGPUWorkbench() == nil
}

func gpuProjectPath(profile, input string) (string, error) {
	if !isGPUWorkbenchProfile(profile) || len(input) < 3 || input[1] != ':' || (input[2] != '\\' && input[2] != '/') {
		return input, nil
	}
	data, err := exec.Command("/usr/bin/wslpath", "-a", "-u", input).Output()
	if err != nil || !filepath.IsAbs(strings.TrimSpace(string(data))) {
		return "", errors.New("无法在 Cage GPU 中访问此 Windows 项目路径")
	}
	return strings.TrimSpace(string(data)), nil
}

func protectGPUWindowsPaths(profile, root string) error {
	if !isGPUWorkbenchProfile(profile) {
		return nil
	}
	data, err := os.ReadFile("/etc/cage-gpu/windows-paths")
	locations := strings.Split(strings.TrimSpace(string(data)), "\n")
	if err != nil || len(locations) != 3 {
		return errors.New("Cage GPU 无法确认 Windows 的受保护目录")
	}
	root = strings.ToLower(root)
	home := strings.ToLower(locations[0])
	private := []string{filepath.Join(home, ".claude-cage"), filepath.Dir(strings.ToLower(locations[1])), strings.ToLower(locations[2])}
	if cage.StorageContains(root, home) || cage.StorageContains(root, "/mnt") || filepath.Dir(root) == "/mnt" {
		return errors.New("请选择具体项目，不能共享 Windows 主目录或整个磁盘")
	}
	for _, folder := range private {
		if cage.StoragePathsOverlap(root, folder) {
			return errors.New("Windows 上的 Cage 程序、配置和虚拟磁盘目录不能共享")
		}
	}
	return nil
}

func nativeGPUPath(connection ClientContext, target string) string {
	if runtime.GOOS == "windows" && connection.DesktopGateway && connection.Mode == "local" && connection.ServerPlatform == "linux" && path.IsAbs(target) {
		return `\\wsl.localhost\` + wslg.WorkbenchDistro + strings.ReplaceAll(path.Clean(target), "/", `\`)
	}
	return target
}

func (d *desktopLocal) releaseGPU(ctx context.Context, expected DesktopLocalStatus, stop bool) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	data, err := json.Marshal(gpuReleaseRequest{Expected: expected, Stop: stop})
	if err != nil {
		return err
	}
	if _, err := d.gpu.Control(ctx, "release", bytes.NewReader(data)); err != nil {
		return gpuControlError(err, "无法释放 Cage GPU 后台")
	}
	return nil
}
