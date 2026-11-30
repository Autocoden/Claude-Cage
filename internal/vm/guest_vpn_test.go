package vm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestGuestVPNBridgeAuthenticatesForwardedProxy(t *testing.T) {
	token := strings.Repeat("a", 64)
	for _, test := range []struct {
		name string
		key  string
		ok   bool
	}{
		{name: "trusted", key: token, ok: true},
		{name: "stale loopback listener", key: strings.Repeat("b", 64)},
	} {
		t.Run(test.name, func(t *testing.T) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			transcript := make(chan []byte, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					transcript <- nil
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(time.Second))
				preface := make([]byte, 43)
				if _, err := io.ReadFull(conn, preface); err != nil {
					transcript <- nil
					return
				}
				mac := hmac.New(sha256.New, []byte(test.key))
				_, _ = mac.Write(preface)
				_, _ = conn.Write(mac.Sum(nil))
				var methods [3]byte
				if _, err := io.ReadFull(conn, methods[:]); err != nil {
					transcript <- preface
					return
				}
				_, _ = conn.Write([]byte{5, 2})
				request := make([]byte, 11+len(token))
				if _, err := io.ReadFull(conn, request); err != nil {
					transcript <- preface
					return
				}
				_, _ = conn.Write([]byte{1, 0})
				transcript <- append(preface, request...)
			}()
			err = authenticateGuestVPNProxy(context.Background(), listener.Addr().String(), token)
			if (err == nil) != test.ok {
				t.Fatalf("unexpected bridge authentication result: %v", err)
			}
			received := <-transcript
			if !bytes.HasPrefix(received, []byte("CAGE-VPN/1\x00")) {
				t.Fatal("missing guest VPN authentication preface")
			}
			if bytes.Contains(received, []byte(token)) != test.ok {
				t.Fatal("token was sent before authenticating the forwarded proxy")
			}
		})
	}
}
