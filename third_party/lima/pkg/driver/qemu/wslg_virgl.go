// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// WSLgVirGLDisplay is a Cage display mode. SDL uses a private X server for its
// OpenGL context while Cage continues to show the guest over its usual VNC.
const WSLgVirGLDisplay = "cage-wslg-virgl"

func IsVirGLDisplay(display string) bool {
	return display == "egl-headless" || display == WSLgVirGLDisplay
}

// ProbeWSLgVirGL verifies the same host renderer used when starting a VM.
func ProbeWSLgVirGL(ctx context.Context) error {
	_, stop, err := startWSLgVirGL(ctx)
	if err == nil {
		stop()
	}
	return err
}

func startWSLgVirGL(ctx context.Context) (_ []string, stop func(), err error) {
	startup, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "cage-virgl-x11-")
	if err != nil {
		return nil, nil, err
	}
	serverCtx, stopServer := context.WithCancel(ctx)
	var server *exec.Cmd
	cleanup := func() {
		stopServer()
		if server != nil && server.Process != nil {
			_ = server.Wait()
		}
		_ = os.RemoveAll(dir)
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	auth := filepath.Join(dir, "Xauthority")
	if err := os.WriteFile(auth, nil, 0600); err != nil {
		return nil, nil, err
	}
	var random [18]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, nil, err
	}
	// WSLg's read-only X socket directory prevents Xvfb's automatic display
	// selection. An explicit number can listen on the Linux abstract socket.
	number := strconv.Itoa(100 + int(binary.BigEndian.Uint16(random[16:]))%60000)
	display := ":" + number
	authorize := exec.CommandContext(startup, "xauth", "-f", auth, "source", "-")
	authorize.Stdin = strings.NewReader("add " + display + " . " + hex.EncodeToString(random[:16]) + "\n")
	if err := authorize.Run(); err != nil {
		return nil, nil, fmt.Errorf("initializing private X11 authorization: %w", err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer reader.Close()
	defer writer.Close()
	if deadline, ok := startup.Deadline(); ok {
		if err := reader.SetReadDeadline(deadline); err != nil {
			return nil, nil, err
		}
	}
	server = exec.CommandContext(serverCtx, "Xvfb", display, "-displayfd", "3", "-screen", "0", "1024x768x24", "-nolisten", "tcp", "-auth", auth)
	server.Cancel = func() error { return server.Process.Signal(syscall.SIGTERM) }
	server.WaitDelay = 2 * time.Second
	server.ExtraFiles = []*os.File{writer}
	if err := server.Start(); err != nil {
		return nil, nil, fmt.Errorf("starting private Xvfb display: %w", err)
	}
	_ = writer.Close()
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		return nil, nil, fmt.Errorf("waiting for private Xvfb display: %w", err)
	}
	if strings.TrimSpace(line) != number {
		return nil, nil, errors.New("Xvfb returned an invalid display number")
	}
	probe := exec.CommandContext(startup, "glxinfo", "-B")
	probe.Env = append(os.Environ(), "LC_ALL=C", "DISPLAY="+display, "XAUTHORITY="+auth,
		"SDL_VIDEODRIVER=x11", "GALLIUM_DRIVER=d3d12", "LIBGL_ALWAYS_SOFTWARE=false")
	info, err := probe.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("checking WSL D3D12 OpenGL renderer: %w", err)
	}
	if !hasWSLgHardwareRenderer(string(info)) {
		return nil, nil, errors.New("private Xvfb display did not select a hardware D3D12 renderer")
	}
	return probe.Env, cleanup, nil
}

func hasWSLgHardwareRenderer(info string) bool {
	for line := range strings.SplitSeq(info, "\n") {
		renderer, ok := strings.CutPrefix(line, "OpenGL renderer string: ")
		if !ok {
			continue
		}
		renderer = strings.ToLower(renderer)
		for _, software := range []string{"llvmpipe", "softpipe", "swiftshader", "lavapipe", "software", "basic render", "warp"} {
			if strings.Contains(renderer, software) {
				return false
			}
		}
		return strings.Contains(info, "\ndirect rendering: Yes\n") &&
			strings.Contains(info, "Accelerated: yes\n") && strings.Contains(renderer, "d3d12")
	}
	return false
}
