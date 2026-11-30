package workbench

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/sylvinus/agent-vm/internal/cage"
	"github.com/sylvinus/agent-vm/internal/managedproxy"
)

// Reserved or occupied preferred ports must not stop the controller (#179).
func TestListenControllerFallsBackWhenPreferredPortsAreTaken(t *testing.T) {
	var held []net.Listener
	defer func() {
		for _, l := range held {
			l.Close()
		}
	}()
	for port := controllerFirstPort; port < controllerFirstPort+controllerPortCount; port++ {
		l, err := listenLoopback(port)
		if err != nil {
			continue // Already unavailable, which is the condition under test.
		}
		held = append(held, l)
	}
	profile := t.TempDir()
	first, port, err := listenController(profile)
	if err != nil {
		t.Fatal(err)
	}
	if port >= controllerFirstPort && port < controllerFirstPort+controllerPortCount {
		t.Fatalf("listener used preferred port %d although all were held", port)
	}
	var record controllerPortRecord
	b, err := os.ReadFile(filepath.Join(profile, "control-port.json"))
	if err != nil || json.Unmarshal(b, &record) != nil || record.Port != port {
		t.Fatalf("fallback port was not remembered: %s %v", b, err)
	}
	first.Close()
	second, again, err := listenController(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if again != port {
		t.Fatalf("restart moved the origin from port %d to %d", port, again)
	}
}

func TestListenControllerPrefersStablePortRange(t *testing.T) {
	profile := t.TempDir()
	l, port, err := listenController(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if port >= controllerFirstPort && port < controllerFirstPort+controllerPortCount {
		if _, err := os.Stat(filepath.Join(profile, "control-port.json")); !os.IsNotExist(err) {
			t.Fatalf("preferred port wrote a fallback record: %v", err)
		}
	}
}

func TestManagedControllerRespectsOfflineSiblingPort(t *testing.T) {
	base := t.TempDir()
	first := filepath.Join(base, cage.ManagedEnvironmentDirectory, "0000000001")
	second := filepath.Join(base, cage.ManagedEnvironmentDirectory, "0000000002")
	initial, port, err := listenManagedController(first, base)
	if err != nil {
		t.Fatal(err)
	}
	initial.Close()
	// The first environment is offline. The second may not claim its origin
	// even if an earlier control record contains the same port.
	if err := writePrivate(filepath.Join(second, "control-port.json"), controllerPortRecord{Port: port}); err != nil {
		t.Fatal(err)
	}
	other, otherPort, err := listenManagedController(second, base)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if otherPort == port {
		t.Fatal("managed controllers used the same origin")
	}
	restarted, again, err := listenManagedController(first, base)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if again != port {
		t.Fatalf("first controller restarted on port %d, want %d", again, port)
	}
}

func TestDefaultControllerFallbackRespectsOfflineProxyPort(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("managed environment support is Windows-only")
	}
	for port := controllerFirstPort; port < controllerFirstPort+controllerPortCount; port++ {
		if listener, err := listenLoopback(port); err == nil {
			defer listener.Close()
		}
	}
	base := t.TempDir()
	sibling := filepath.Join(base, cage.ManagedEnvironmentDirectory, "0000000002")
	if err := managedproxy.InitializeProfile(sibling); err != nil {
		t.Fatal(err)
	}
	proxy, err := managedproxy.Load(sibling)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(base, "control-port.json"), controllerPortRecord{Port: proxy.Port}); err != nil {
		t.Fatal(err)
	}
	listener, port, err := listenController(base)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if port == proxy.Port {
		t.Fatal("default fallback controller claimed a stopped environment's proxy port")
	}
}
