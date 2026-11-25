// Package wslg launches a standalone Claude Desktop in a dedicated WSL2 distro.
package wslg

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"

	"github.com/sylvinus/agent-vm/internal/cage"
)

//go:embed initialize.sh
var initialize string

//go:embed install.sh
var install string

//go:embed desktop.sh
var desktop string

const distro = "Cage-WSLg"

const usage = `Usage: cage wslg <install|status|open>

  install [--storage ABSOLUTE_PATH]  Install or update the dedicated WSL2 distro
  status     Check the installed version and the actual WSLg OpenGL renderer
  open       Open Claude Desktop as a separate Windows window through WSLg

This mode uses WSL networking and WSLg clipboard integration. It has its own
home and login, separate from the Cage QEMU environment and its proxy policy.
`

func Run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprint(out, usage)
		return err
	}
	action := args[0]
	var storage string
	if action == "install" {
		options := flag.NewFlagSet("cage wslg install", flag.ContinueOnError)
		options.SetOutput(errOut)
		options.StringVar(&storage, "storage", "", "absolute directory for the new WSLg distro")
		if err := options.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if options.NArg() != 0 {
			return errors.New("用法：cage wslg install [--storage ABSOLUTE_PATH]")
		}
		if storage != "" && !filepath.IsAbs(storage) {
			return errors.New("--storage 需要绝对路径")
		}
	} else if len(args) != 1 || (action != "status" && action != "open") {
		return errors.New("用法：cage wslg <install|status|open>")
	}
	if runtime.GOOS != "windows" {
		return errors.New("WSLg 模式需要 Windows 和已安装的 WSL2")
	}
	wsl := filepath.Join(os.Getenv("SystemRoot"), "System32", "wsl.exe")
	if _, err := os.Stat(wsl); err != nil {
		return errors.New("未找到 wsl.exe，请先安装带 WSLg 的 WSL2")
	}
	command := func(arguments ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, wsl, arguments...)
		cmd.Env = append(os.Environ(), "WSL_UTF8=1")
		return cmd
	}
	invoke := func(script string, arguments ...string) error {
		cmd := command(arguments...)
		cmd.Stdin = strings.NewReader(script)
		cmd.Stdout = out
		cmd.Stderr = errOut
		return cmd.Run()
	}
	data, err := command("--list", "--quiet").Output()
	if err != nil {
		// WSL can return a failure for an installed, empty distro list.
		// Installation below still goes through the official WSL prerequisite check.
		if action != "install" || command("--version").Run() != nil {
			return fmt.Errorf("无法读取 WSL 发行版列表，请先安装或更新 WSL：%w", err)
		}
	}
	registered := containsDistro(data, distro)
	if registered && storage != "" {
		return errors.New("Cage-WSLg 已注册；更新时请省略 --storage")
	}
	if action == "install" && !registered {
		if storage == "" {
			storage = filepath.Join(os.Getenv("LOCALAPPDATA"), "Cage-WSLg")
		}
		if !filepath.IsAbs(storage) {
			return errors.New("无法找到当前用户的本地应用数据目录")
		}
		root := filepath.Clean(storage)
		if err := os.MkdirAll(root, 0700); err != nil {
			return err
		}
		fmt.Fprintln(out, "正在从 WSL 官方源安装独立的 Cage-WSLg Debian 发行版…")
		if err := invoke("", "--install", "--distribution", "Debian", "--name", distro,
			"--location", filepath.Join(root, "Distro"), "--version", "2", "--no-launch", "--web-download"); err != nil {
			return fmt.Errorf("无法注册 Cage-WSLg：%w", err)
		}
		if err := invoke(initialize, distroCommand("root")...); err != nil {
			return fmt.Errorf("无法初始化 Cage-WSLg 的账户和挂载配置：%w", err)
		}
		if err := invoke("", "--terminate", distro); err != nil {
			return fmt.Errorf("无法重启 Cage-WSLg 以应用配置：%w", err)
		}
		registered = true
	}
	if !registered {
		return errors.New("请先运行 cage wslg install")
	}
	if action == "install" {
		if err := invoke(cage.ClaudeDesktopAPTScript()+"\n"+install, distroCommand("root")...); err != nil {
			return fmt.Errorf("Cage-WSLg 安装未完成，可重新运行安装命令：%w", err)
		}
		return invoke(desktop, append(distroCommand("cagedesktop"), "status")...)
	}
	if action == "open" {
		fmt.Fprintln(out, "正在打开 WSLg Claude Desktop。此窗口使用 WSL 网络及剪贴板。")
	}
	return invoke(desktop, append(distroCommand("cagedesktop"), action)...)
}

func distroCommand(user string) []string {
	return []string{"--distribution", distro, "--user", user, "--cd", "/", "--exec", "/bin/bash", "-s", "--"}
}

func containsDistro(data []byte, name string) bool {
	if bytes.IndexByte(data, 0) >= 0 {
		units := make([]uint16, 0, len(data)/2)
		for i := 0; i+1 < len(data); i += 2 {
			units = append(units, uint16(data[i])|uint16(data[i+1])<<8)
		}
		data = []byte(string(utf16.Decode(units)))
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(line, "\ufeff")), name) {
			return true
		}
	}
	return false
}
