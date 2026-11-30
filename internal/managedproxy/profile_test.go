package managedproxy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInitializeProfilePreservesDistinctPrivateEndpoints(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	if err := InitializeProfile(first); err != nil {
		t.Fatal(err)
	}
	one, err := Load(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := InitializeProfile(second, one.Port); err != nil {
		t.Fatal(err)
	}
	two, err := Load(second)
	if err != nil {
		t.Fatal(err)
	}
	if one.Port == defaultPort || two.Port == defaultPort || one.Port == two.Port || one.Auth == two.Auth {
		t.Fatal("profiles share a proxy endpoint or credentials")
	}
	if info, err := os.Stat(filepath.Join(Dir(first), "sources.json")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("proxy store was not persisted: %v", err)
	}
	if err := InitializeProfile(first, two.Port); !errors.Is(err, os.ErrExist) {
		t.Fatalf("initializing an existing profile returned %v", err)
	}
	unchanged, err := Load(first)
	if err != nil || unchanged.Auth != one.Auth || unchanged.Port != one.Port {
		t.Fatalf("existing proxy endpoint changed: %v", err)
	}
}
