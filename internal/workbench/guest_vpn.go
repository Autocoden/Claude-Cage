package workbench

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/sylvinus/agent-vm/internal/cage"
	"github.com/sylvinus/agent-vm/internal/containerenv"
	"github.com/sylvinus/agent-vm/internal/diagnostics"
	"github.com/sylvinus/agent-vm/internal/managedproxy"
	"github.com/sylvinus/agent-vm/internal/netguard"
	"github.com/sylvinus/agent-vm/internal/vm"
)

const guestVPNDisconnected = "实例内 VPN 尚未连接，外网保持关闭"

type guestVPNRequest struct {
	Enabled     bool   `json:"enabled"`
	Device      string `json:"device"`
	GatewayHost string `json:"gateway_host"`
	GatewayPort int    `json:"gateway_port"`
	CountryCode string `json:"country_code"`
}

type guestVPNView struct {
	Supported bool `json:"supported"`
	guestVPNRequest
}

type guestVPNState struct {
	mu         sync.Mutex
	bridge     io.Closer
	config     cage.GuestVPNConfig
	retryCheck time.Time
}

func sameGuestVPN(a, b *cage.GuestVPNConfig) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func (s *Server) guestVPNSupported() bool {
	return supportsLocalEnvironments() && !s.clientOnly && !s.desktopEntry && !containerenv.Configured(s.profile)
}

func (s *Server) effectiveAccountProxyNode(node string) string {
	if node != "" {
		if cfg, err := loadConfig(s.configPath); err == nil && cfg.GuestVPN != nil {
			return ""
		}
	}
	return node
}

func (s *Server) getGuestVPN(w http.ResponseWriter, r *http.Request) {
	view := guestVPNView{Supported: s.guestVPNSupported() && s.hasTrustedView(r)}
	if view.Supported {
		cfg, err := loadConfig(s.configPath)
		if err != nil {
			requestError(w, err)
			return
		}
		if v := cfg.GuestVPN; v != nil {
			view.guestVPNRequest = guestVPNRequest{
				Enabled: true, Device: v.Device, GatewayHost: v.GatewayHost,
				GatewayPort: v.GatewayPort, CountryCode: cfg.ExitPolicy.CountryCode,
			}
		}
	}
	jsonReply(w, view)
}

func (s *Server) setGuestVPN(w http.ResponseWriter, r *http.Request) {
	if !s.guestVPNSupported() || !s.hasTrustedView(r) {
		http.Error(w, "请在这台电脑的 Cage 本机工作台配置实例内 VPN", http.StatusForbidden)
		return
	}
	var payload struct {
		guestVPNRequest
		Enabled *bool `json:"enabled"`
	}
	if !readJSON(w, r, &payload, 4<<10) {
		return
	}
	if payload.Enabled == nil {
		http.Error(w, "请明确指定启用或停用实例内 VPN", http.StatusBadRequest)
		return
	}
	in := payload.guestVPNRequest
	in.Enabled = *payload.Enabled
	in.Device = strings.TrimSpace(in.Device)
	in.GatewayHost = strings.ToLower(strings.TrimSpace(in.GatewayHost))
	in.CountryCode = strings.ToUpper(strings.TrimSpace(in.CountryCode))
	if in.Enabled && (in.GatewayPort < 1024 || in.GatewayPort > 65535 || in.GatewayPort == 19365) {
		http.Error(w, "实例内 VPN 网关端口应为 1024–65535，且不能使用保留端口 19365", http.StatusBadRequest)
		return
	}
	s.launchRequest(w, r, "guest-vpn", func() error { return s.applyGuestVPN(in) })
}

func guestVPNExitPolicy(country string) cage.ExitPolicy {
	if country == "" {
		return cage.ExitPolicy{Mode: "dynamic", Scope: "any"}
	}
	return cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: country}
}

func (s *Server) applyGuestVPN(in guestVPNRequest) error {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return err
	}
	old := cfg
	var reservedPort *net.TCPListener
	defer func() {
		if reservedPort != nil {
			_ = reservedPort.Close()
		}
	}()
	if in.Enabled {
		if !s.limaEnvironmentPrepared() {
			return errors.New("请先完成本机 Linux 环境安装")
		}
		if err := old.RequireManagedProxy(s.profile); err != nil {
			return err
		}
		port, token := 0, ""
		if old.GuestVPN != nil {
			port, token = old.GuestVPN.HostPort, old.GuestVPN.Token
		} else {
			reservedPort, err = s.reserveGuestVPNPort()
			if err != nil {
				return err
			}
			port = reservedPort.Addr().(*net.TCPAddr).Port
			token = randomToken()
		}
		cfg.GuestVPN = &cage.GuestVPNConfig{
			HostPort: port, Token: token, Device: in.Device,
			GatewayHost: in.GatewayHost, GatewayPort: in.GatewayPort,
		}
		cfg.ExitPolicy = guestVPNExitPolicy(in.CountryCode)
		if err = cfg.Validate(); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(s.operationContext(), 5*time.Second)
		_, err = publicVPNGateway(ctx, in.GatewayHost, in.GatewayPort)
		cancel()
		if err != nil {
			return err
		}
		if old.GuestVPN == nil {
			// Keep the original node's policy available for an explicit return
			// to managed proxy mode. VPN observations never change this anchor.
			if err = s.saveExitPolicyConfig(old); err != nil {
				return err
			}
		} else if *old.GuestVPN == *cfg.GuestVPN && old.ExitPolicy == cfg.ExitPolicy {
			return nil
		}
	} else {
		if old.GuestVPN == nil {
			return nil
		}
		store, err := managedproxy.Applied(s.profile, old.ProxyURL, old.ProxyRevision)
		if err != nil {
			return err
		}
		cfg.GuestVPN = nil
		cfg.ExitPolicy = store.ExitPolicies[store.Selected].Normalized()
		if err = cfg.Validate(); err != nil {
			return err
		}
	}
	running := s.vmRunning()
	if running {
		if err = s.stopEnvironment(); err != nil {
			return err
		}
	}
	if err = writePrivate(s.configPath, cfg); err != nil {
		return err
	}
	if reservedPort != nil {
		_ = reservedPort.Close()
		reservedPort = nil
	}
	s.jobs.execution().settingsSaved()
	s.mu.Lock()
	s.location = nil
	s.exitProbeError, s.locationError, s.safety.monitorError = "", "", ""
	s.safety.ExitIP = ""
	s.safety.VerifiedAt = time.Time{}
	s.safety.Report, s.safety.Gate = nil, nil
	s.recovery = networkRecovery{}
	s.proxyNetworkLost = false
	s.proxyInterfaceLost, s.proxyInterfaceError = false, ""
	s.mu.Unlock()
	if running {
		return s.startEnvironment(false)
	}
	return nil
}

func publicVPNGateway(ctx context.Context, host string, port int) (netip.Addr, error) {
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err == nil {
		var policy netguard.Policy
		for _, address := range addresses {
			address = address.Unmap()
			if address.Is4() && policy.Allows("tcp", netip.AddrPortFrom(address, uint16(port))) {
				return address, nil
			}
		}
	}
	return netip.Addr{}, errors.New("实例内 VPN 网关必须可解析为独立的公网 IPv4 地址")
}

func (s *Server) reserveGuestVPNPort() (*net.TCPListener, error) {
	registry, _ := localEnvironmentRegistryForProfile(s.profile)
	environments, err := registry.list()
	if err != nil {
		return nil, err
	}
	reserved := make(map[int]bool)
	for _, env := range environments {
		profile := filepath.Dir(env.ConfigPath)
		store, err := managedproxy.Load(profile)
		if err != nil {
			return nil, err
		}
		reserved[store.Port] = true
		if cfg, err := loadConfig(env.ConfigPath); err == nil && cfg.GuestVPN != nil {
			reserved[cfg.GuestVPN.HostPort] = true
		}
	}
	for range 16 {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return nil, err
		}
		port := l.Addr().(*net.TCPAddr).Port
		if !reserved[port] && (port < controllerFirstPort || port >= controllerFirstPort+controllerPortCount) {
			return l, nil
		}
		_ = l.Close()
	}
	return nil, errProxyPortReserved
}

func (s *Server) ensureGuestVPNBridge(cfg *cage.GuestVPNConfig) error {
	state := &s.guestVPN
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.bridge != nil {
		if state.config == *cfg && guestVPNBridgeAlive(state.bridge) {
			return nil
		}
		_ = state.bridge.Close()
		state.bridge = nil
	}
	ctx, cancel := context.WithTimeout(s.operationContext(), 5*time.Second)
	address, err := publicVPNGateway(ctx, cfg.GatewayHost, cfg.GatewayPort)
	cancel()
	if err != nil {
		return err
	}
	bridge, err := vm.StartGuestVPNBridge(s.lifetimeContext(), vm.GuestVPNBridgeOptions{
		HostPort: cfg.HostPort, Token: cfg.Token, Device: cfg.Device,
		GatewayHost: address.String(), GatewayPort: cfg.GatewayPort,
	}, func(ctx context.Context, args []string, command string) *exec.Cmd {
		return s.sshCommandWithForwarding(ctx, append(args, s.sshTarget(), "--", command)...)
	})
	if err != nil {
		return err
	}
	state.bridge, state.config = bridge, *cfg
	return nil
}

func guestVPNBridgeAlive(bridge io.Closer) bool {
	if checked, ok := bridge.(interface{ Done() <-chan struct{} }); ok {
		select {
		case <-checked.Done():
			return false
		default:
		}
	}
	return true
}

func (s *Server) closeGuestVPNBridge() {
	state := &s.guestVPN
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.bridge != nil {
		_ = state.bridge.Close()
		state.bridge = nil
	}
	state.config = cage.GuestVPNConfig{}
	state.retryCheck = time.Time{}
}

func (s *Server) guestVPNConnected(cfg *cage.GuestVPNConfig) bool {
	ctx, cancel := context.WithTimeout(s.operationContext(), 3*time.Second)
	defer cancel()
	check := "test -r " + shellescape.Quote("/sys/class/net/"+cfg.Device+"/tun_flags") +
		" && /usr/sbin/ip -4 -o address show dev " + shellescape.Quote(cfg.Device) + " scope global 2>/dev/null"
	resp, err := s.guest(ctx, check)
	return err == nil && strings.TrimSpace(string(resp)) != ""
}

func (s *Server) markGuestVPNDisconnected(reason string) {
	s.mu.Lock()
	gate := s.safety.Gate
	s.mu.Unlock()
	if gate == nil || gate.Mode != cage.GateClosed || gate.Reason != reason {
		_ = s.closeProxyGate(reason)
	}
	s.mu.Lock()
	s.safety.ExitIP, s.safety.monitorError = "", reason
	s.location = nil
	s.safety.VerifiedAt = time.Time{}
	s.recovery = networkRecovery{}
	s.proxyNetworkLost = true
	s.mu.Unlock()
}

// Called under the lifecycle lock. Reconnection requests the same full safety
// check as normal egress; neither the bridge nor a tunnel device grants access.
func (s *Server) monitorGuestVPN(cfg *cage.GuestVPNConfig) {
	s.mu.Lock()
	ready := s.ready && !s.closing && !s.networkPaused
	s.mu.Unlock()
	if !ready || !s.vmRunning() || s.busy() {
		return
	}
	if err := s.ensureGuestVPNBridge(cfg); err != nil {
		reason := "实例内 VPN 转接启动失败，外网保持关闭"
		s.mu.Lock()
		previous := s.safety.monitorError
		s.mu.Unlock()
		if previous != reason {
			_ = diagnostics.New(s.profile).Record("warn", "guest-vpn", err.Error())
		}
		s.markGuestVPNDisconnected(reason)
		return
	}
	if !s.guestVPNConnected(cfg) {
		s.markGuestVPNDisconnected(guestVPNDisconnected)
		return
	}
	s.mu.Lock()
	open := s.networkOpenLocked(time.Now())
	s.mu.Unlock()
	if open || time.Now().Before(s.guestVPN.retryCheck) {
		return
	}
	s.guestVPN.retryCheck = time.Now().Add(30 * time.Second)
	_, _ = s.submitJob("guest-vpn-recheck", s.runSafetyCheck)
}
