package qemu

import "testing"

func TestWSLgVirGLHardwareRenderer(t *testing.T) {
	for _, tc := range []struct {
		name, direct, accelerated, renderer string
		want                                bool
	}{
		{"D3D12 GPU", "Yes", "yes", "D3D12 (AMD Radeon Graphics)", true},
		{"D3D12 software", "Yes", "yes", "D3D12 (Microsoft Basic Render Driver)", false},
		{"llvmpipe", "Yes", "no", "llvmpipe (LLVM 19.1.7, 256 bits)", false},
		{"indirect", "No", "yes", "D3D12 (NVIDIA GeForce RTX 5070)", false},
		{"unaccelerated", "Yes", "no", "D3D12 (NVIDIA GeForce RTX 5070)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := "display: :0\ndirect rendering: " + tc.direct +
				"\n    Accelerated: " + tc.accelerated + "\nOpenGL renderer string: " + tc.renderer + "\n"
			if got := hasWSLgHardwareRenderer(info); got != tc.want {
				t.Fatalf("hardware renderer = %v, want %v", got, tc.want)
			}
		})
	}
}
