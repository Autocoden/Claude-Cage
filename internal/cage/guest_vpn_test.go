package cage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func testGuestVPNConfig() GuestVPNConfig {
	return GuestVPNConfig{
		HostPort: 41231, Token: strings.Repeat("a", 64), Device: "cage-forti0",
		GatewayHost: "vpn.example.test", GatewayPort: 10443,
	}
}

func TestGuestVPNConfigIsOptInAndChangesFingerprint(t *testing.T) {
	c := DefaultConfig()
	withoutVPN, err := json.Marshal(c)
	if err != nil || strings.Contains(string(withoutVPN), "guest_vpn") {
		t.Fatalf("default configuration unexpectedly contains guest VPN: %v", err)
	}
	var restored Config
	if err := json.Unmarshal(withoutVPN, &restored); err != nil || restored.Validate() != nil {
		t.Fatalf("could not load original configuration: %v", err)
	}
	original := restored.Fingerprint()
	vpn := testGuestVPNConfig()
	c.GuestVPN = &vpn
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	enabled := c.Fingerprint()
	if enabled == original {
		t.Fatal("enabling VPN did not invalidate the prior report fingerprint")
	}
	vpn.Token = strings.Repeat("b", 64)
	if c.Fingerprint() == enabled {
		t.Fatal("rotating VPN credentials did not invalidate the prior report fingerprint")
	}
	vpn.HostPort = 17896
	if c.Validate() == nil {
		t.Fatal("the former managed proxy port was accepted for the VPN bridge")
	}
}

func TestGuestVPNAuthenticatesBridgeBeforeSOCKS(t *testing.T) {
	for _, valid := range []bool{true, false} {
		conn, peer := net.Pipe()
		done := make(chan error, 1)
		token := testGuestVPNConfig().Token
		go func() {
			frame := make([]byte, len(guestVPNBridgePrefix)+32)
			if _, err := io.ReadFull(peer, frame); err != nil {
				done <- err
				return
			}
			if string(frame[:len(guestVPNBridgePrefix)]) != guestVPNBridgePrefix {
				done <- errors.New("incorrect bridge authentication prefix")
				return
			}
			proof := make([]byte, sha256.Size)
			if valid {
				mac := hmac.New(sha256.New, []byte(token))
				_, _ = mac.Write(frame)
				proof = mac.Sum(nil)
			}
			_, err := peer.Write(proof)
			done <- err
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := authenticateGuestVPNBridge(ctx, conn, token)
		cancel()
		conn.Close()
		peer.Close()
		if peerErr := <-done; peerErr != nil {
			t.Fatal(peerErr)
		}
		if (err == nil) != valid {
			t.Fatalf("bridge authentication result %v, valid=%t", err, valid)
		}
	}
}

func TestGuestVPNEgressFailsClosed(t *testing.T) {
	c := DefaultConfig()
	vpn := testGuestVPNConfig()
	c.GuestVPN = &vpn
	egress, err := NewEgress(c)
	if err != nil {
		t.Fatal(err)
	}
	offline := errors.New("tunnel unavailable")
	var attempts []string
	egress.connect = guestVPNTestDialer(func(_ context.Context, _, address string) (net.Conn, error) {
		attempts = append(attempts, address)
		return nil, offline
	})
	conn, err := egress.DialContext(context.Background(), "tcp", "ipv4.geojs.io:443")
	if conn != nil || !errors.Is(err, offline) {
		t.Fatalf("unavailable bridge returned unexpected result: %v, %v", conn, err)
	}
	if len(attempts) != 1 || attempts[0] != "127.0.0.1:41231" {
		t.Fatalf("unexpected dial attempts: %v", attempts)
	}
	if strings.Contains(err.Error(), vpn.Token) {
		t.Fatal("connection error disclosed VPN proxy credentials")
	}
}

type guestVPNTestDialer func(context.Context, string, string) (net.Conn, error)

func (f guestVPNTestDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}
