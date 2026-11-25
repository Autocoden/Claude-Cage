package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sylvinus/agent-vm/internal/host"
	"github.com/sylvinus/agent-vm/internal/remotehost"
	"github.com/sylvinus/agent-vm/internal/wslg"
)

func TestGPUDefaultKeepsAnExistingWindowsEnvironment(t *testing.T) {
	for _, existing := range []string{"account.json", "environment.json", "environment-storage.json", "guest-profile.json", "state"} {
		t.Run(existing, func(t *testing.T) {
			profile := t.TempDir()
			if !preferGPUForProfile(profile) {
				t.Fatal("a fresh profile must use the installer GPU default")
			}
			file := filepath.Join(profile, existing)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("existing"), 0600); err != nil {
				t.Fatal(err)
			}
			if preferGPUForProfile(profile) {
				t.Fatal("an existing environment must keep its backend")
			}
		})
	}
}

func TestGPUDefaultIgnoresAnEmptyImportedHostList(t *testing.T) {
	profile := t.TempDir()
	entry := filepath.Join(profile, "desktop-entry")
	store := remotehost.NewStore(entry)
	if err := store.ImportOnce(profile); err != nil {
		t.Fatal(err)
	}
	if !preferGPUForProfile(profile) {
		t.Fatal("an empty host list must keep the fresh GPU default")
	}
	_, err := store.Upsert(remotehost.HostProfile{Name: "existing", Host: "localhost", Port: 22, User: "cage", Auth: remotehost.AuthConfig{Kind: "agent"}})
	if err != nil {
		t.Fatal(err)
	}
	if preferGPUForProfile(profile) {
		t.Fatal("an existing SSH connection must keep the previous routing")
	}
}

func TestGPUDefaultRemembersAnEstablishedGPUWorkbench(t *testing.T) {
	profile := t.TempDir()
	marker := gpuPreference(profile)
	if err := host.EnsurePrivateDir(filepath.Dir(marker)); err != nil {
		t.Fatal(err)
	}
	if err := host.CreatePrivateFile(marker, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "desktop-entry", "remote-hosts.json"), []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if !preferGPUForProfile(profile) {
		t.Fatal("adding an SSH host must preserve an established GPU workbench")
	}
}

func TestManagedGPUWorkbenchDefaultsToVirGL(t *testing.T) {
	if err := checkGPUWorkbench(); err != nil {
		t.Skip("requires the dedicated Cage-GPU WSL workbench")
	}
	s := Server{profile: filepath.Dir(wslg.WorkbenchConfig)}
	if got := s.guestGPUDefault(); got != "virgl" {
		t.Fatalf("managed GPU profile defaults to %q, want virgl", got)
	}
}
