package vm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/sylvinus/agent-vm/internal/netguard"
)

const guestVPNProxyPort = 19365

var guestVPNDevice = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,14}$")
var guestVPNHostname = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9.\\-]{0,252}$")
var guestVPNToken = regexp.MustCompile("^[a-f0-9]{64}$")

//go:embed guest-vpn-proxy.py
var guestVPNProxy string

// GuestVPNBridgeOptions describes a localhost-only, authenticated proxy for
// one instance, plus its separate reverse connection to the VPN gateway.
type GuestVPNBridgeOptions struct {
	HostPort    int
	Token       string
	Device      string
	GatewayHost string
	GatewayPort int
}

type guestVPNBridge struct {
	cancel context.CancelFunc
	in     io.WriteCloser
	done   chan struct{}
	once   sync.Once
}

// guestVPNStartupOutput retains a small amount of SSH stderr for classifying
// failures. None of it is returned or logged because the guest can write it.
type guestVPNStartupOutput struct{ buf bytes.Buffer }

func (o *guestVPNStartupOutput) Write(p []byte) (int, error) {
	size := min(len(p), 4096-o.buf.Len())
	_, _ = o.buf.Write(p[:size])
	return len(p), nil
}

func guestVPNStartupError(message string, err error) error {
	message = strings.ToLower(message)
	switch {
	case strings.Contains(message, "remote port forwarding failed"):
		return errors.New("guest VPN SSH gateway reverse forward could not start")
	case strings.Contains(message, "address already in use"):
		return errors.New("guest VPN SSH proxy listen port is already in use")
	case strings.Contains(message, "permission denied"):
		return errors.New("guest VPN management SSH authentication failed")
	case strings.Contains(message, "sudo:"):
		return errors.New("guest VPN helper could not start with sudo")
	case strings.Contains(message, "python3:") || strings.Contains(message, "traceback"):
		return errors.New("guest VPN Python helper could not start")
	}
	if err != nil {
		return fmt.Errorf("guest VPN management SSH exited: %w", err)
	}
	return errors.New("guest VPN management SSH closed during startup")
}

func (b *guestVPNBridge) Done() <-chan struct{} { return b.done }

func (b *guestVPNBridge) Close() error {
	b.once.Do(func() {
		// EOF lets the helper release its own route and rule gracefully.
		_ = b.in.Close()
		select {
		case <-b.done:
		case <-time.After(2 * time.Second):
		}
		b.cancel()
		<-b.done
	})
	return nil
}

// StartGuestVPNBridge uses the caller's per-instance private management SSH
// command. No process-wide Lima home participates in selecting the instance.
// The reverse forward is fixed to a public gateway address, and the local
// forward never listens outside Windows loopback.
func StartGuestVPNBridge(lifetime context.Context, o GuestVPNBridgeOptions, ssh func(context.Context, []string, string) *exec.Cmd) (io.Closer, error) {
	if o.HostPort < 1024 || o.HostPort > 65535 || o.GatewayPort < 1024 || o.GatewayPort > 65535 ||
		o.GatewayPort == guestVPNProxyPort || !guestVPNToken.MatchString(o.Token) ||
		!guestVPNDevice.MatchString(o.Device) || !guestVPNHostname.MatchString(o.GatewayHost) {
		return nil, errors.New("invalid guest VPN bridge settings")
	}
	setup, setupCancel := context.WithTimeout(lifetime, 15*time.Second)
	defer setupCancel()
	gateway, err := guestVPNGateway(setup, o.GatewayHost, uint16(o.GatewayPort))
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(o.HostPort))
	ctx, cancel := context.WithCancel(lifetime)
	relay, err := startGuestVPNGatewayRelay(ctx, netip.AddrPortFrom(gateway, uint16(o.GatewayPort)))
	if err != nil {
		cancel()
		return nil, err
	}
	args := []string{"-T", "-o", "ExitOnForwardFailure=yes",
		"-L", fmt.Sprintf("%s:127.0.0.1:%d", addr, guestVPNProxyPort),
		"-R", fmt.Sprintf("127.0.0.1:%d:%s", o.GatewayPort, relay)}
	cmd := ssh(ctx, args,
		"exec sudo -n python3 -I -u -c "+shellescape.Quote(
			"import sys; s=sys.stdin.buffer; exec(compile(s.read(int(s.readline())), '<Cage guest VPN>', 'exec'))"))
	stderr := &guestVPNStartupOutput{}
	cmd.Stderr = stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	bridge := &guestVPNBridge{cancel: cancel, in: in, done: make(chan struct{})}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		cancel()
		return nil, err
	}
	var exitError error
	go func() {
		exitError = cmd.Wait()
		cancel()
		close(bridge.done)
	}()
	result := make(chan error, 1)
	go func() {
		settings, err := json.Marshal(struct {
			Device string
			Token  string
			Port   int
		}{o.Device, o.Token, guestVPNProxyPort})
		if err == nil {
			_, err = fmt.Fprintf(in, "%d\n%s%s\n", len(guestVPNProxy), guestVPNProxy, settings)
		}
		if err == nil {
			err = waitGuestVPNProxy(setup, bridge.done, addr, o.Token)
		}
		result <- err
	}()
	select {
	case err = <-result:
	case <-setup.Done():
		err = setup.Err()
	case <-bridge.done:
		err = guestVPNStartupError(stderr.buf.String(), exitError)
	}
	if err != nil {
		select {
		case <-bridge.done:
			return nil, guestVPNStartupError(stderr.buf.String(), exitError)
		default:
		}
		_ = bridge.Close()
		return nil, err
	}
	return bridge, nil
}

// The reverse forward has no user-supplied destination. Each connection pairs
// the authenticated SSH channel with the one checked gateway on a physical
// uplink, without letting OpenSSH dial via the host's system default route.
func startGuestVPNGatewayRelay(ctx context.Context, gateway netip.AddrPort) (string, error) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return "", err
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	go func() {
		defer stop()
		defer listener.Close()
		slots := make(chan struct{}, 8)
		for {
			conn, err := listener.AcceptTCP()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					relayGuestVPNGateway(ctx, conn, gateway)
				}()
			default:
				_ = conn.Close()
			}
		}
	}()
	return listener.Addr().String(), nil
}

func relayGuestVPNGateway(ctx context.Context, guest *net.TCPConn, gateway netip.AddrPort) {
	defer guest.Close()
	dial, cancel := context.WithTimeout(ctx, 12*time.Second)
	upstream, err := dialGuestVPNGateway(dial, gateway)
	cancel()
	if err != nil {
		return
	}
	defer upstream.Close()
	stop := context.AfterFunc(ctx, func() {
		_ = upstream.Close()
		_ = guest.Close()
	})
	defer stop()
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(upstream, guest)
		_ = upstream.CloseWrite()
		close(copied)
	}()
	_, _ = io.Copy(guest, upstream)
	_ = guest.CloseWrite()
	<-copied
}

func guestVPNGateway(ctx context.Context, name string, port uint16) (netip.Addr, error) {
	address, err := netip.ParseAddr(name)
	addresses := []netip.Addr{address}
	if err != nil {
		addresses, err = net.DefaultResolver.LookupNetIP(ctx, "ip4", name)
		if err != nil {
			return netip.Addr{}, errors.New("could not resolve the guest VPN gateway")
		}
	}
	var policy netguard.Policy
	for _, address := range addresses {
		if address.Is4() && policy.Allows("tcp", netip.AddrPortFrom(address, port)) {
			return address, nil
		}
	}
	return netip.Addr{}, errors.New("guest VPN gateway requires a public IPv4 address")
}

func waitGuestVPNProxy(ctx context.Context, done <-chan struct{}, addr, token string) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if authenticateGuestVPNProxy(ctx, addr, token) == nil {
			return nil
		}
		select {
		case <-done:
			return errors.New("guest VPN SSH bridge exited before SOCKS authentication")
		case <-ctx.Done():
			return errors.New("guest VPN SOCKS authentication did not become ready")
		case <-tick.C:
		}
	}
}

func authenticateGuestVPNProxy(ctx context.Context, addr, token string) error {
	probe, cancel := context.WithTimeout(ctx, 180*time.Millisecond)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(probe, "tcp4", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := probe.Deadline()
	_ = conn.SetDeadline(deadline)
	auth := errors.New("guest VPN SOCKS bridge rejected authentication")
	preface := append([]byte("CAGE-VPN/1\x00"), make([]byte, 32)...)
	if _, err := rand.Read(preface[11:]); err != nil {
		return err
	}
	if _, err := conn.Write(preface); err != nil {
		return err
	}
	var signed [sha256.Size]byte
	if _, err := io.ReadFull(conn, signed[:]); err != nil {
		return auth
	}
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write(preface)
	if !hmac.Equal(signed[:], mac.Sum(nil)) {
		return auth
	}
	if _, err := conn.Write([]byte{5, 1, 2}); err != nil {
		return err
	}
	var response [2]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil || response != [2]byte{5, 2} {
		return auth
	}
	var request bytes.Buffer
	request.Write([]byte{1, 8})
	request.WriteString("cage-vpn")
	request.WriteByte(byte(len(token)))
	request.WriteString(token)
	if _, err := conn.Write(request.Bytes()); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, response[:]); err != nil || response != [2]byte{1, 0} {
		return auth
	}
	return nil
}
