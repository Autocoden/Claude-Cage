//go:build !windows

package vm

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

func dialGuestVPNGateway(context.Context, netip.AddrPort) (*net.TCPConn, error) {
	return nil, errors.New("guest VPN gateway binding is only supported on Windows")
}
