package workbench

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sylvinus/agent-vm/internal/cage"
)

func TestProbeGuestVPNLatencyExcludesConnectionSetup(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/generate_204" {
			http.Redirect(w, r, "/generate_204", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, netw, addr string) (net.Conn, error) {
		timer := time.NewTimer(120 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return (&net.Dialer{}).DialContext(ctx, netw, addr)
		}
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	start := time.Now()
	delay, err := probeGuestVPNLatency(t.Context(), client, target.URL+"/generate_204")
	if err != nil || delay < 1 || time.Since(start)-time.Duration(delay)*time.Millisecond < 110*time.Millisecond {
		t.Fatalf("latency included connection setup or was unavailable: %d ms (%v)", delay, err)
	}
	if _, err := probeGuestVPNLatency(t.Context(), client, target.URL+"/redirect"); err == nil {
		t.Fatal("accepted a redirect from the latency target")
	}
}

func TestGuestVPNLatencyChecksTheActiveGrant(t *testing.T) {
	s := initializationWaitServer(t)
	published := *s.safety.Gate
	if err := s.checkGuestVPNLatencyGate(published, published.Configuration); err != nil {
		t.Fatalf("active gate rejected: %v", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*cage.GateStatus)
	}{
		{"closed", func(g *cage.GateStatus) { g.Mode = cage.GateClosed }},
		{"expired", func(g *cage.GateStatus) { g.Until = time.Now().Add(-time.Second) }},
		{"new epoch", func(g *cage.GateStatus) { g.Epoch++ }},
		{"new run", func(g *cage.GateStatus) { g.RunID = "new run" }},
		{"new configuration", func(g *cage.GateStatus) { g.Configuration = "new configuration" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observed := published
			tc.change(&observed)
			if err := s.checkGuestVPNLatencyGate(observed, published.Configuration); err == nil {
				t.Fatal("accepted a stale or closed gate")
			}
		})
	}
	s.networkPaused = true
	if err := s.checkGuestVPNLatencyGate(published, published.Configuration); err == nil {
		t.Fatal("accepted a paused network")
	}
}
