package workbench

import (
	"errors"
	"net"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sylvinus/agent-vm/internal/managedproxy"
)

func TestLocalProxyPortReservationKeepsOfflineAndPendingEndpoints(t *testing.T) {
	base := t.TempDir()
	registry, _ := localEnvironmentRegistryForProfile(base)
	sibling := filepath.Join(registry.directory(), "0000000002")
	if err := writePrivate(filepath.Join(sibling, localEnvironmentRecordFile), "Second"); err != nil {
		t.Fatal(err)
	}
	if err := managedproxy.InitializeProfile(sibling); err != nil {
		t.Fatal(err)
	}
	old, err := managedproxy.Load(base)
	if err != nil {
		t.Fatal(err)
	}
	other, err := managedproxy.Load(sibling)
	if err != nil {
		t.Fatal(err)
	}
	if release, err := reserveLocalProxyPortChange(t.Context(), base, old.Port, other.Port); !errors.Is(err, errProxyPortReserved) {
		if release != nil {
			release()
		}
		t.Fatalf("offline sibling port was accepted: %v", err)
	}
	listener, err := listenLoopback(0)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	release, err := reserveLocalProxyPortChange(t.Context(), base, old.Port, port)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	locked, err := acquireControllerLaunch(t.Context(), registry.directory())
	if err != nil {
		t.Fatal(err)
	}
	pending, err := pendingProxyPorts(registry.directory())
	locked.Close()
	if err != nil || !slices.Contains(pending, old.Port) || !slices.Contains(pending, port) {
		t.Fatalf("pending change did not reserve both endpoints: %v %v", pending, err)
	}
	if release, err := reserveLocalProxyPortChange(t.Context(), sibling, other.Port, port); !errors.Is(err, errProxyPortReserved) {
		if release != nil {
			release()
		}
		t.Fatalf("pending sibling port was accepted: %v", err)
	}
	release()
	finished, err := reserveLocalProxyPortChange(t.Context(), sibling, other.Port, port)
	if err != nil {
		t.Fatal(err)
	}
	finished()
}
