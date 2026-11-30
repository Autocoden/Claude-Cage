package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/sylvinus/agent-vm/internal/cage"
	"github.com/sylvinus/agent-vm/internal/managedproxy"
	"github.com/sylvinus/agent-vm/internal/paths"
)

const (
	controllerFirstPort = 17777
	controllerPortCount = 31
)

type controllerPortRecord struct {
	Port int `json:"port"`
}

// listenController keeps the workbench origin stable, because the origin
// scopes its cookies and browser storage. Windows can reserve whole port
// blocks for Hyper-V, WSL or container networking, which may cover every
// preferred port. The system then assigns a free port. It is remembered, so
// later starts keep that origin while it stays available.
func listenController(profile string) (net.Listener, int, error) {
	if base, managed := cage.ManagedEnvironmentBase(profile); runtime.GOOS == "windows" && managed {
		return listenManagedController(profile, base)
	}
	for port := controllerFirstPort; port < controllerFirstPort+controllerPortCount; port++ {
		if listener, err := listenLoopback(port); err == nil {
			return listener, port, nil
		}
	}
	if runtime.GOOS == "windows" {
		base := profile
		if paths.Equal(filepath.Base(profile), "desktop-entry") {
			base = filepath.Dir(profile)
		}
		return listenManagedController(profile, base)
	}
	if port := readControllerPort(profile); port != 0 {
		if listener, err := listenLoopback(port); err == nil {
			return listener, port, nil
		}
	}
	listener, err := listenLoopback(0)
	if err != nil {
		return nil, 0, fmt.Errorf("无法在本机回环地址上监听工作台端口: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if port < 1024 {
		listener.Close()
		return nil, 0, fmt.Errorf("系统分配的工作台端口 %d 无效", port)
	}
	// Losing the record only costs the stable origin, not the start.
	_ = writePrivate(filepath.Join(profile, "control-port.json"), controllerPortRecord{Port: port})
	return listener, port, nil
}

func readControllerPort(profile string) int {
	var record controllerPortRecord
	b, err := os.ReadFile(filepath.Join(profile, "control-port.json"))
	if err != nil || json.Unmarshal(b, &record) != nil || record.Port < 1024 || record.Port > 65535 {
		return 0
	}
	return record.Port
}

// Keep a managed controller's origin stable. Allocate under the registry
// lock so a stopped environment's recorded port is still reserved for it.
func listenManagedController(profile, base string) (net.Listener, int, error) {
	root := filepath.Join(base, cage.ManagedEnvironmentDirectory)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lock, err := acquireControllerLaunch(ctx, root)
	if err != nil {
		return nil, 0, err
	}
	defer lock.Close()
	reserved := make(map[int]bool)
	if gateway := filepath.Dir(desktopConfigPath(filepath.Join(base, "config.json"))); !paths.Equal(gateway, profile) {
		reserved[readControllerPort(gateway)] = true
	}
	reserve := func(other string) {
		if !paths.Equal(other, profile) {
			reserved[readControllerPort(other)] = true
		}
		if proxy, err := managedproxy.Load(other); err == nil {
			reserved[proxy.Port] = true
		}
	}
	reserve(base)
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, 0, err
	}
	for _, entry := range entries {
		if entry.IsDir() && cage.IsManagedEnvironmentID(entry.Name()) {
			reserve(filepath.Join(root, entry.Name()))
		}
	}
	pending, err := pendingProxyPorts(root)
	if err != nil {
		return nil, 0, err
	}
	for _, port := range pending {
		reserved[port] = true
	}
	if port := readControllerPort(profile); !reserved[port] && port != 0 {
		if listener, err := listenLoopback(port); err == nil {
			return listener, port, nil
		}
	}
	for attempt := 0; attempt < 32; attempt++ {
		listener, err := listenLoopback(0)
		if err != nil {
			return nil, 0, err
		}
		port := listener.Addr().(*net.TCPAddr).Port
		if port < 1024 || reserved[port] || port >= controllerFirstPort && port < controllerFirstPort+controllerPortCount {
			_ = listener.Close()
			continue
		}
		if err := writePrivate(filepath.Join(profile, "control-port.json"), controllerPortRecord{Port: port}); err != nil {
			_ = listener.Close()
			return nil, 0, err
		}
		return listener, port, nil
	}
	return nil, 0, errors.New("无法为此 Cage 环境分配工作台端口，请重试")
}

func listenLoopback(port int) (net.Listener, error) {
	return net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
}
