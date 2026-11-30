package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sylvinus/agent-vm/internal/cage"
	"github.com/sylvinus/agent-vm/internal/managedproxy"
	"github.com/sylvinus/agent-vm/internal/paths"
)

func TestLocalEnvironmentPrivateStateAndTransfers(t *testing.T) {
	base := filepath.Join(t.TempDir(), "cage")
	registry := &localEnvironmentRegistry{defaultConfig: filepath.Join(base, "existing.json")}
	if err := writePrivate(registry.defaultConfig, defaultConfig()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "account.json"), []byte("existing account"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := registry.create("测试 A")
	if err != nil {
		t.Fatal(err)
	}
	second, err := registry.create("测试 B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.create(" 测试 a "); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err := registry.get("../outside"); err == nil {
		t.Fatal("path accepted as an environment ID")
	}
	defaultEnvironment, err := registry.get(defaultLocalEnvironmentID)
	if err != nil || defaultEnvironment.ConfigPath != registry.defaultConfig {
		t.Fatalf("default configuration changed: %v, %v", defaultEnvironment, err)
	}
	defaultProxy, err := managedproxy.Load(base)
	if err != nil {
		t.Fatal(err)
	}
	allocated := map[int]bool{defaultProxy.Port: true}
	for _, environment := range []localEnvironment{first, second} {
		profile := filepath.Dir(environment.ConfigPath)
		proxy, err := managedproxy.Load(profile)
		if err != nil || allocated[proxy.Port] || len(proxy.Sources) != 0 {
			t.Fatalf("unexpected proxy port or shared routes: %d %v", proxy.Port, err)
		}
		allocated[proxy.Port] = true
		if _, err := os.Stat(filepath.Join(profile, "account.json")); !os.IsNotExist(err) {
			t.Fatalf("existing account copied into %s: %v", environment.ID, err)
		}
		s := &Server{profile: profile, configPath: environment.ConfigPath}
		if err := s.prepareEnvironment(); err != nil {
			t.Fatal(err)
		}
		if !paths.Equal(s.environmentDir(), cage.DefaultEnvironmentDir(profile)) || cage.StoragePathsOverlap(s.environmentDir(), cage.DefaultEnvironmentDir(base)) {
			t.Fatalf("overlapping or unexpected transfer location for %s", environment.ID)
		}
	}
	firstProfile, secondProfile := filepath.Dir(first.ConfigPath), filepath.Dir(second.ConfigPath)
	firstDownloads, secondDownloads := cage.DefaultEnvironmentDir(firstProfile), cage.DefaultEnvironmentDir(secondProfile)
	if cage.StoragePathsOverlap(firstDownloads, secondDownloads) {
		t.Fatal("environment transfer roots overlap")
	}
	for _, request := range [][2]string{
		{base, firstDownloads}, {firstProfile, secondDownloads}, {firstProfile, secondProfile},
		{firstProfile, cage.ManagedEnvironmentTransferRoot(base)},
	} {
		if _, err := validateWorkspace(request[1], request[0]); err == nil {
			t.Fatalf("%s obtained a grant for %s", request[0], request[1])
		}
	}
	if data, err := os.ReadFile(filepath.Join(base, "account.json")); err != nil || string(data) != "existing account" {
		t.Fatalf("existing account changed: %v", err)
	}
}
