package workbench

import "golang.org/x/sys/windows/registry"

func gpuInstallerEnabled() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall\ClaudeCage`, registry.QUERY_VALUE)
	if err != nil {
		return true
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue("GPUBackend")
	return err != nil || value != 0
}
