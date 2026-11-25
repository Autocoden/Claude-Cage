package vm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lima-vm/lima/v2/pkg/limatmpl"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

func TestVirGLQEMUCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, display, device, requiredDisplay, wantError string
		arch                                              limatype.Arch
	}{
		{"amd64", "egl-headless", "virtio-vga-gl", "egl-headless", "", limatype.X8664},
		{"arm64", "egl-headless", "virtio-gpu-gl-pci", "egl-headless", "", limatype.AARCH64},
		{"WSL2", "sdl", "virtio-vga-gl", "sdl", "", limatype.X8664},
		{"display missing", "none", "virtio-vga-gl", "egl-headless", "egl-headless", limatype.X8664},
		{"device missing", "egl-headless", "virtio-vga", "egl-headless", "virtio-vga-gl", limatype.X8664},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe := filepath.Join(t.TempDir(), "qemu")
			t.Setenv("TEST_VIRGL_DISPLAY", tc.display)
			t.Setenv("TEST_VIRGL_DEVICE", tc.device)
			if err := os.WriteFile(exe, []byte(`#!/bin/sh
case "$1 $2" in
  '-display help') printf 'Available display backend types:\n%s\n' "$TEST_VIRGL_DISPLAY" ;;
  "-device $TEST_VIRGL_DEVICE,help") exit 0 ;;
  *) exit 1 ;;
esac
`), 0700); err != nil {
				t.Fatal(err)
			}
			err := checkVirGLQEMU(t.Context(), exe, tc.arch, tc.requiredDisplay)
			if (tc.wantError == "" && err != nil) || (tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError))) {
				t.Fatalf("got %v, want %q", err, tc.wantError)
			}
		})
	}
}

func TestVirGLDebianImagesUsePinnedStandardKernel(t *testing.T) {
	path := "../../third_party/lima/templates/_images/debian-13.yaml"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	template := &limatmpl.Template{Locator: path, Bytes: data}
	if err := template.Unmarshal(); err != nil {
		t.Fatal(err)
	}
	for _, variant := range []string{"generic", "genericcloud"} {
		data, err := cageDebianImages(template.Config.Images, variant)
		if err != nil {
			t.Fatal(err)
		}
		var images []limatype.Image
		if err := json.Unmarshal(data, &images); err != nil {
			t.Fatal(err)
		}
		arches := map[limatype.Arch]bool{}
		for _, image := range images {
			if image.Variant != variant || !strings.Contains(image.Location, "/debian-13-"+variant+"-") || image.Digest.Validate() != nil {
				t.Fatalf("unexpected %s guest image: %+v", variant, image)
			}
			arches[image.Arch] = true
		}
		if !arches[limatype.X8664] || !arches[limatype.AARCH64] {
			t.Fatalf("missing %s image for a supported architecture", variant)
		}
	}
}
