package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopVirGLProbe(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || exec.Command(bash, "-c", "test -c /dev/null").Run() != nil {
		t.Skip("requires Bash with a character device")
	}
	for _, tc := range []struct {
		name, mode, direct, renderer string
		wantError                    bool
	}{
		{"default", "0", "No", "llvmpipe", false},
		{"accelerated", "1", "Yes", "virgl (AMD Radeon)", false},
		{"software fallback", "1", "Yes", "virgl (llvmpipe)", true},
		{"indirect context", "1", "No", "virgl (AMD Radeon)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			script := strings.NewReplacer("cage_desktop_virgl=0", "cage_desktop_virgl="+tc.mode,
				"/dev/dri/renderD128", "/dev/null", "LC_ALL=C timeout 5 /usr/bin/glxinfo -B", "cage_fake_gl").Replace(desktopGraphics)
			testScript := `set -euo pipefail
cage_fake_gl() { printf 'direct rendering: %s\nOpenGL renderer string: %s\n' "$TEST_DIRECT" "$TEST_RENDERER"; }
` + script + `
cage_check_desktop_graphics
printf '%s|%s\n' "${cage_vnc_graphics[*]}" "${cage_electron_graphics[*]}"
`
			cmd := exec.Command(bash, "-s")
			cmd.Dir = base
			cmd.Env = append(os.Environ(), "TEST_DIRECT="+tc.direct, "TEST_RENDERER="+tc.renderer, "XDG_RUNTIME_DIR=.")
			cmd.Stdin = strings.NewReader(testScript)
			output, err := cmd.CombinedOutput()
			if (err != nil) != tc.wantError {
				t.Fatalf("probe exit: %v, output: %s", err, output)
			}
			evidence, readErr := os.ReadFile(filepath.Join(base, "virgl-renderer"))
			if tc.mode == "0" || tc.wantError {
				if !os.IsNotExist(readErr) {
					t.Fatalf("unexpected evidence: %q %v", evidence, readErr)
				}
				return
			}
			if readErr != nil || strings.TrimSpace(string(evidence)) != tc.renderer ||
				!strings.Contains(string(output), "-rendernode /dev/null|--use-gl=angle --use-angle=gl --enable-zero-copy") {
				t.Fatalf("missing renderer or launch flags: %q %v %s", evidence, readErr, output)
			}
		})
	}
}
