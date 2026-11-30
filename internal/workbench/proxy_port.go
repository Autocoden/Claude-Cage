package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sylvinus/agent-vm/internal/managedproxy"
	"github.com/sylvinus/agent-vm/internal/paths"
)

var errProxyPortReserved = errors.New("Cage 代理端口已被占用，请更换独立端口")

const proxyPortLockPrefix = "proxy-port-"
const proxyPortLockSuffix = ".lock"

// pendingProxyPorts must be called while holding the registry lock. A process
// exit releases its port claims, including after an interrupted proxy change.
func pendingProxyPorts(root string) ([]int, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var ports []int
	for _, entry := range entries {
		number, ok := strings.CutPrefix(entry.Name(), proxyPortLockPrefix)
		if !ok {
			continue
		}
		number, ok = strings.CutSuffix(number, proxyPortLockSuffix)
		port, parseErr := strconv.Atoi(number)
		if !ok || parseErr != nil || port < 1024 || port > 65535 {
			continue
		}
		filename := filepath.Join(root, entry.Name())
		file, err := openControlLockFile(filename, os.O_RDWR)
		if err != nil {
			return nil, err
		}
		err = lockController(file)
		_ = file.Close()
		if controllerLockContended(err) {
			ports = append(ports, port)
		} else if err != nil {
			return nil, err
		} else {
			_ = os.Remove(filename)
		}
	}
	return ports, nil
}

// reserveLocalProxyPortChange protects the destination and the previous port
// until service startup has committed or rolled back the settings. It releases
// the registry lock before starting or stopping the VM and proxy services.
func reserveLocalProxyPortChange(ctx context.Context, profile string, previous, port int) (func(), error) {
	registry, _ := localEnvironmentRegistryForProfile(profile)
	root := registry.directory()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	registryLock, err := acquireControllerLaunch(ctx, root)
	if err != nil {
		return nil, err
	}
	defer registryLock.Close()
	if port >= controllerFirstPort && port < controllerFirstPort+controllerPortCount ||
		port == readControllerPort(filepath.Dir(desktopConfigPath(registry.defaultConfig))) {
		return nil, errProxyPortReserved
	}
	environments, err := registry.list()
	if err != nil {
		return nil, err
	}
	for _, environment := range environments {
		other := filepath.Dir(environment.ConfigPath)
		if cfg, err := loadConfig(environment.ConfigPath); err == nil && cfg.GuestVPN != nil && port == cfg.GuestVPN.HostPort {
			return nil, errProxyPortReserved
		}
		if port == readControllerPort(other) {
			return nil, errProxyPortReserved
		}
		if !paths.Equal(profile, other) {
			proxy, err := managedproxy.Load(other)
			if err != nil {
				return nil, fmt.Errorf("无法读取环境 %s 的代理端口：%w", environment.Name, err)
			}
			if port == proxy.Port {
				return nil, errProxyPortReserved
			}
		}
	}
	pending, err := pendingProxyPorts(root)
	if err != nil {
		return nil, err
	}
	if slices.Contains(pending, port) || slices.Contains(pending, previous) {
		return nil, errProxyPortReserved
	}
	var held []*os.File
	release := func() {
		for _, file := range held {
			_ = file.Close()
		}
		held = nil
	}
	for _, claim := range []int{previous, port} {
		filename := filepath.Join(root, fmt.Sprintf("%s%d%s", proxyPortLockPrefix, claim, proxyPortLockSuffix))
		file, err := openControlLockFile(filename, os.O_CREATE|os.O_RDWR)
		if err != nil {
			release()
			return nil, err
		}
		held = append(held, file)
		if err := lockController(file); err != nil {
			release()
			if controllerLockContended(err) {
				return nil, errProxyPortReserved
			}
			return nil, err
		}
	}
	return release, nil
}
