package workbench

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sylvinus/agent-vm/internal/cage"
	"github.com/sylvinus/agent-vm/internal/host"
	"github.com/sylvinus/agent-vm/internal/managedproxy"
)

const defaultLocalEnvironmentID = "default"
const localEnvironmentRecordFile = "desktop-environment.json"

type localEnvironment struct {
	ID         string
	Name       string
	ConfigPath string
}

type localEnvironmentRegistry struct {
	defaultConfig string
}

func supportsLocalEnvironments() bool { return runtime.GOOS == "windows" && runtime.GOARCH == "amd64" }

func (r *localEnvironmentRegistry) directory() string {
	return filepath.Join(filepath.Dir(r.defaultConfig), cage.ManagedEnvironmentDirectory)
}

func localEnvironmentRegistryForProfile(profile string) (*localEnvironmentRegistry, bool) {
	base, managed := cage.ManagedEnvironmentBase(profile)
	return &localEnvironmentRegistry{defaultConfig: filepath.Join(base, "config.json")}, managed
}

func validEnvironmentName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && utf8.RuneCountInString(name) <= 80 &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

func realEnvironmentDirectory(info os.FileInfo) bool {
	return info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0
}

func (r *localEnvironmentRegistry) list() ([]localEnvironment, error) {
	environments := []localEnvironment{{ID: defaultLocalEnvironmentID, Name: "默认环境", ConfigPath: r.defaultConfig}}
	root := r.directory()
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return environments, nil
	}
	if err != nil || !realEnvironmentDirectory(info) {
		return nil, errors.New("本机环境登记目录不可用")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		id := entry.Name()
		if !cage.IsManagedEnvironmentID(id) {
			continue
		}
		profile := filepath.Join(root, id)
		info, err := entry.Info()
		if err != nil || !realEnvironmentDirectory(info) {
			return nil, errors.New("本机环境目录不可用")
		}
		record := filepath.Join(profile, localEnvironmentRecordFile)
		if err := host.CheckPrivateFile(record); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// A profile becomes visible after all private files are ready.
				continue
			}
			return nil, err
		}
		var name string
		data, err := os.ReadFile(record)
		if err != nil || len(data) > 4096 || json.Unmarshal(data, &name) != nil || !validEnvironmentName(name) {
			return nil, errors.New("本机环境登记记录无效")
		}
		environments = append(environments, localEnvironment{ID: id, Name: name, ConfigPath: filepath.Join(profile, "config.json")})
	}
	return environments, nil
}

func (r *localEnvironmentRegistry) get(id string) (localEnvironment, error) {
	if id == defaultLocalEnvironmentID {
		return localEnvironment{ID: id, Name: "默认环境", ConfigPath: r.defaultConfig}, nil
	}
	if cage.IsManagedEnvironmentID(id) {
		environments, err := r.list()
		if err != nil {
			return localEnvironment{}, err
		}
		for _, environment := range environments {
			if environment.ID == id {
				return environment, nil
			}
		}
	}
	return localEnvironment{}, errors.New("本机环境不存在，请刷新环境列表")
}

func (r *localEnvironmentRegistry) create(name string) (localEnvironment, error) {
	name = strings.TrimSpace(name)
	if !validEnvironmentName(name) {
		return localEnvironment{}, errors.New("请输入有效的环境名称，最多 80 个字符")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lock, err := acquireControllerLaunch(ctx, r.directory())
	if err != nil {
		return localEnvironment{}, err
	}
	defer lock.Close()
	environments, err := r.list()
	if err != nil {
		return localEnvironment{}, err
	}
	ports := make([]int, 0, len(environments))
	for _, environment := range environments {
		if strings.EqualFold(name, environment.Name) {
			return localEnvironment{}, errors.New("已有同名的本机环境")
		}
		proxy, err := managedproxy.Load(filepath.Dir(environment.ConfigPath))
		if err != nil {
			return localEnvironment{}, fmt.Errorf("无法读取环境 %s 的代理端口：%w", environment.Name, err)
		}
		ports = append(ports, proxy.Port)
		if cfg, err := loadConfig(environment.ConfigPath); err == nil && cfg.GuestVPN != nil {
			ports = append(ports, cfg.GuestVPN.HostPort)
		}
		ports = append(ports, readControllerPort(filepath.Dir(environment.ConfigPath)))
	}
	ports = append(ports, readControllerPort(filepath.Dir(desktopConfigPath(r.defaultConfig))))
	pendingPorts, err := pendingProxyPorts(r.directory())
	if err != nil {
		return localEnvironment{}, err
	}
	ports = append(ports, pendingPorts...)
	var raw [5]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return localEnvironment{}, err
	}
	id := hex.EncodeToString(raw[:])
	profile := filepath.Join(r.directory(), id)
	if err = os.Mkdir(profile, 0700); err != nil {
		return localEnvironment{}, err
	}
	record := filepath.Join(profile, localEnvironmentRecordFile)
	defer func() {
		if _, err := os.Lstat(record); errors.Is(err, os.ErrNotExist) {
			// This process exclusively created the unpublished directory.
			_ = os.RemoveAll(profile)
		}
	}()
	if err = host.EnsurePrivateDir(profile); err != nil {
		return localEnvironment{}, err
	}
	config := filepath.Join(profile, "config.json")
	if err = writePrivate(config, defaultConfig()); err != nil {
		return localEnvironment{}, err
	}
	if err = managedproxy.InitializeProfile(profile, ports...); err != nil {
		return localEnvironment{}, err
	}
	data, err := json.Marshal(name)
	if err != nil {
		return localEnvironment{}, err
	}
	if err = host.CreatePrivateFile(record, data); err != nil {
		return localEnvironment{}, err
	}
	return localEnvironment{ID: id, Name: name, ConfigPath: config}, nil
}
