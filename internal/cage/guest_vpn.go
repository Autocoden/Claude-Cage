package cage

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sylvinus/agent-vm/internal/netguard"
)

const guestVPNBridgePrefix = "CAGE-VPN/1\x00"
const guestVPNBridgeUser = "cage-vpn"

// GuestVPNConfig routes this profile through a private listener on the host.
// The listener carries the authenticated connection to this profile's guest.
// The ordinary managed proxy settings are kept for an explicit mode change.
type GuestVPNConfig struct {
	HostPort    int    `json:"host_port"`
	Token       string `json:"token"`
	Device      string `json:"device"`
	GatewayHost string `json:"gateway_host"`
	GatewayPort int    `json:"gateway_port"`
}

var (
	guestVPNDevice = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_.-]{0,14}$")
	gatewayLabel   = regexp.MustCompile("^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")
)

func (v GuestVPNConfig) Validate() error {
	if v.HostPort < 1 || v.HostPort > 65535 || v.GatewayPort < 1 || v.GatewayPort > 65535 {
		return errors.New("实例内 VPN 需要有效的转接端口和网关端口")
	}
	if _, err := hex.DecodeString(v.Token); len(v.Token) != 64 || err != nil || strings.ToLower(v.Token) != v.Token {
		return errors.New("实例内 VPN 转接凭据无效")
	}
	if !guestVPNDevice.MatchString(v.Device) {
		return errors.New("实例内 VPN 接口名无效")
	}
	if !validGuestVPNGateway(v.GatewayHost, uint16(v.GatewayPort)) {
		return errors.New("实例内 VPN 网关必须是公网 IPv4 地址或完整域名")
	}
	return nil
}

func validGuestVPNGateway(host string, port uint16) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Is4() && (&netguard.Policy{}).Allows("tcp", netip.AddrPortFrom(ip, port))
	}
	if len(host) > 253 || !strings.Contains(host, ".") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !gatewayLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (v GuestVPNConfig) proxyURL() *url.URL {
	return &url.URL{
		Scheme: "socks5",
		User:   url.UserPassword(guestVPNBridgeUser, v.Token),
		Host:   net.JoinHostPort("127.0.0.1", strconv.Itoa(v.HostPort)),
	}
}

// Prove the identity of the private bridge before starting SOCKS negotiation.
// An unrelated listener occupying the port must never become an alternate exit.
func authenticateGuestVPNBridge(ctx context.Context, conn net.Conn, token string) error {
	var preface [len(guestVPNBridgePrefix) + 32]byte
	copy(preface[:], guestVPNBridgePrefix)
	if _, err := rand.Read(preface[len(guestVPNBridgePrefix):]); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	n, err := conn.Write(preface[:])
	if err != nil {
		return err
	}
	if n != len(preface) {
		return io.ErrShortWrite
	}
	var proof [sha256.Size]byte
	if _, err := io.ReadFull(conn, proof[:]); err != nil {
		return err
	}
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write(preface[:])
	if !hmac.Equal(proof[:], mac.Sum(nil)) {
		return errors.New("实例内 VPN 转接身份验证失败")
	}
	return conn.SetDeadline(time.Time{})
}
