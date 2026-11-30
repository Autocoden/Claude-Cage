package managedproxy

import (
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"

	"github.com/sylvinus/agent-vm/internal/host"
)

// InitializeProfile persists a fresh managed proxy configuration. The caller
// serializes profile creation and includes ports assigned to stopped profiles.
func InitializeProfile(profile string, reservedPorts ...int) error {
	dir := Dir(profile)
	if err := host.EnsurePrivateDir(dir); err != nil {
		return err
	}
	for attempt := 0; attempt < 32; attempt++ {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		port := listener.Addr().(*net.TCPAddr).Port
		if port == defaultPort || slices.Contains(reservedPorts, port) {
			_ = listener.Close()
			continue
		}
		store := Store{Version: 1, Port: port, Auth: Token(), Sources: []Source{}}
		data, err := json.MarshalIndent(store, "", "  ")
		if err == nil {
			err = host.CreatePrivateFile(filepath.Join(dir, "sources.json"), data)
		}
		_ = listener.Close()
		return err
	}
	return errors.New("无法为此 Cage 环境分配代理端口，请重试")
}
