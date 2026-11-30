package vm

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"net"
	"net/netip"
	"syscall"
	"unsafe"

	"github.com/sylvinus/agent-vm/internal/managedproxy"
	"golang.org/x/sys/windows"
)

// IP_UNICAST_IF (ws2ipdef.h) takes the interface index in network byte order.
const ipUnicastInterface = 31

func dialGuestVPNGateway(ctx context.Context, gateway netip.AddrPort) (*net.TCPConn, error) {
	name, err := managedproxy.PhysicalInterface(ctx)
	if err != nil {
		return nil, err
	}
	physical, err := net.InterfaceByName(name)
	if err != nil {
		return nil, fmt.Errorf("could not find the physical interface for the guest VPN: %w", err)
	}
	if physical.Index <= 0 || physical.Flags&net.FlagUp == 0 {
		return nil, errors.New("the physical interface for the guest VPN is unavailable")
	}
	source, err := guestVPNPhysicalSource(ctx, uint32(physical.Index))
	if err != nil {
		return nil, err
	}
	index := int(bits.ReverseBytes32(uint32(physical.Index)))
	dialer := net.Dialer{
		LocalAddr: &net.TCPAddr{IP: source.AsSlice()},
		ControlContext: func(_ context.Context, _, _ string, socket syscall.RawConn) error {
			var setErr error
			if err := socket.Control(func(fd uintptr) {
				setErr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastInterface, index)
			}); err != nil {
				return err
			}
			return setErr
		},
	}
	upstream, err := dialer.DialContext(ctx, "tcp4", gateway.String())
	if err != nil {
		return nil, err
	}
	return upstream.(*net.TCPConn), nil
}

func guestVPNPhysicalSource(ctx context.Context, index uint32) (netip.Addr, error) {
	var table *windows.MibUnicastIpAddressTable
	if err := windows.GetUnicastIpAddressTable(windows.AF_INET, &table); err != nil {
		return netip.Addr{}, fmt.Errorf("could not inspect physical IPv4 source addresses: %w", err)
	}
	if table != nil {
		defer windows.FreeMibTable(unsafe.Pointer(table))
		for _, row := range unsafe.Slice(&table.Table[0], int(table.NumEntries)) {
			if err := ctx.Err(); err != nil {
				return netip.Addr{}, err
			}
			if row.InterfaceIndex != index || row.Address.Family != windows.AF_INET ||
				row.DadState != windows.IpDadStatePreferred || row.SkipAsSource != 0 {
				continue
			}
			address := netip.AddrFrom4((*windows.RawSockaddrInet4)(unsafe.Pointer(&row.Address)).Addr)
			if address.IsGlobalUnicast() {
				return address, nil
			}
		}
	}
	return netip.Addr{}, errors.New("no preferred physical IPv4 source for the guest VPN")
}
