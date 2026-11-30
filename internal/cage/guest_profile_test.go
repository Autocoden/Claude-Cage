package cage

import (
	"github.com/sylvinus/agent-vm/internal/guestprofile"
	"os/exec"
	"strings"
	"testing"
)

func TestConfiguredGuestScripts(t *testing.T) {
	p, e := guestprofile.New(guestprofile.Options{Username: "alex", BrowserUsername: "web", AudioName: "speaker123", AudioDescription: "USB Speakers", ExtensionName: "My Tab Layout", DisplayWidth: 1920, DisplayHeight: 1080, BrowserWidth: 1280, BrowserHeight: 720, WebGL: "disabled", Canvas: "blocked"})
	if e != nil {
		t.Fatal(e)
	}
	c := DefaultConfig()
	c.GuestProfile = p
	for name, script := range map[string]string{"setup": c.SetupScript(), "start": c.StartScript()} {
		for _, bad := range []string{"/home/cage", "User=cage\n", "User=cage-browser\n", "-u cage-browser ", "-u cage ", "cage-browser ALL=", "getpwnam('cage')", "getpwnam('cage-browser')", "cage_output", "cage_input", "2880x1800", "--window-size=1440,900", "Cage browser panes"} {
			if strings.Contains(script, bad) {
				t.Fatalf("%s retains %q", name, bad)
			}
		}
		for _, want := range []string{`"-u", "alex", "/usr/local/bin/cage-native-input"`, `"-u", "alex", executable`, "sudo -H -u web xdg-mime", "User=web\n", "/home/alex", "--window-size=1280,720", "--disable-reading-from-canvas", "--disable-webgl", "browser-panes-" + p.ExtensionSuffix, `"name": "My Tab Layout"`, "source_name=speaker123_input", `source_properties="device.description='USB Speakers'"`, "set-default-source speaker123_input", "/usr/local/bin/cage-audio-input", "1920x1080"} {
			if !strings.Contains(script, want) {
				t.Fatalf("%s misses %q", name, want)
			}
		}
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(script)
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("%s invalid: %v %s", name, e, b)
		}
	}
}

func TestGuestRegionScriptUsesConfiguredBrowserAccount(t *testing.T) {
	profile, err := guestprofile.New(guestprofile.Options{Username: "alex", BrowserUsername: "web", BrowserHome: "/home/browsing"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.GuestProfile = profile
	script := cfg.GuestRegionScript()
	for _, want := range []string{
		"sudo -u web env CAGE_LANGUAGE=",
		"sudo systemctl stop cage-browser.service",
		"sudo systemctl start cage-browser.service",
		`Path.home() / "profile/Default/Preferences"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("region script misses %q", want)
		}
	}
	if strings.Contains(script, "sudo -u cage-browser ") {
		t.Error("region script still uses the default browser account")
	}
}

func TestVirGLProvisioningAndCustomHomes(t *testing.T) {
	p, err := guestprofile.New(guestprofile.Options{Username: "alex", BrowserUsername: "web", WorkHome: "/home/projects", BrowserHome: "/home/browsing", GPUBackend: "virgl", GraphicsBackend: "opengl"})
	if err != nil {
		t.Fatal(err)
	}
	c := DefaultConfig()
	c.GuestProfile = p
	if !strings.Contains(c.SetupScript(), "--home-dir /home/browsing") {
		t.Fatal("initial browser account does not use the selected home")
	}
	for name, script := range map[string]string{"setup": c.SetupScript(), "start": c.StartScript()} {
		dependencies := strings.Index(script, "apt-get install -y --no-install-recommends tigervnc")
		dri := strings.Index(script, "# CAGE_VIRGL_SETUP")
		if dependencies < 0 || dri <= dependencies {
			t.Fatalf("%s checks DRI3 before installing TigerVNC", name)
		}
		for _, want := range []string{"/home/projects", "/home/browsing", "--use-angle=gl", "/usr/bin/Xtigervnc :77 -rendernode /dev/dri/renderD128"} {
			if !strings.Contains(script, want) {
				t.Fatalf("%s misses the configured graphics/home path %q", name, want)
			}
		}
		if p.Linux(script) != script {
			t.Fatalf("%s changes on repeated profile rendering", name)
		}
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(script)
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s invalid shell: %v %s", name, err, data)
		}
	}
	desktop := p.Linux(ClaudeDesktopProvisionScript())
	if !strings.Contains(desktop, `Xtigervnc "$DISPLAY" -rendernode /dev/dri/renderD128`) || p.Linux(desktop) != desktop {
		t.Fatal("Desktop display does not retain the chosen render node")
	}
	cmd := exec.Command("bash", "-n")
	cmd.Stdin = strings.NewReader(desktop)
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("invalid Desktop provision shell: %v %s", err, data)
	}
}
