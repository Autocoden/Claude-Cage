package workbench

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"time"

	"github.com/sylvinus/agent-vm/internal/cage"
)

const guestVPNLatencyTimeout = 5 * time.Second

var errGuestVPNLatencyUnavailable = errors.New("实例内 VPN 尚未放行外网，无法测速")

func (s *Server) guestVPNLatency(w http.ResponseWriter, r *http.Request) {
	if !s.guestVPNSupported() || !s.hasTrustedView(r) {
		http.Error(w, "请在 Cage 本机工作台检测实例内 VPN 延迟", http.StatusForbidden)
		return
	}
	var in struct{}
	if !readJSON(w, r, &in, 1024) {
		return
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		requestError(w, err)
		return
	}
	if cfg.GuestVPN == nil {
		http.Error(w, errGuestVPNLatencyUnavailable.Error(), http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*guestVPNLatencyTimeout+2*time.Second)
	defer cancel()
	fingerprint := cfg.Fingerprint()
	gate, err := s.gateClient()
	if err != nil {
		http.Error(w, errGuestVPNLatencyUnavailable.Error(), http.StatusConflict)
		return
	}
	before, err := s.guestVPNLatencyGate(ctx, gate, fingerprint)
	if err != nil {
		http.Error(w, errGuestVPNLatencyUnavailable.Error(), http.StatusConflict)
		return
	}
	egress, err := cage.NewEgress(cfg)
	if err != nil {
		requestError(w, err)
		return
	}
	transport := &http.Transport{DialContext: egress.DialContext, ForceAttemptHTTP2: true, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	target := proxyDelayPrimaryURL
	delay, err := probeGuestVPNLatency(ctx, client, target)
	if err != nil {
		// The fallback is a second fixed HTTPS target on the same VPN.
		if current, gateErr := s.guestVPNLatencyGate(ctx, gate, fingerprint); gateErr != nil || !sameLatencyGate(before, current) {
			http.Error(w, errGuestVPNLatencyUnavailable.Error(), http.StatusConflict)
			return
		}
		target = proxyDelayFallbackURL
		delay, err = probeGuestVPNLatency(ctx, client, target)
	}
	if err != nil {
		http.Error(w, "实例内 VPN 延迟检测未成功", http.StatusBadGateway)
		return
	}
	after, err := s.guestVPNLatencyGate(ctx, gate, fingerprint)
	current, configErr := loadConfig(s.configPath)
	if err != nil || configErr != nil || !sameLatencyGate(before, after) || current.Fingerprint() != fingerprint {
		http.Error(w, errGuestVPNLatencyUnavailable.Error(), http.StatusConflict)
		return
	}
	u, _ := url.Parse(target) // Both targets are fixed HTTPS constants.
	jsonReply(w, proxyDelayReply{Delay: delay, Target: u.Hostname()})
}

func (s *Server) guestVPNLatencyGate(ctx context.Context, client *cage.GateClient, fingerprint string) (cage.GateStatus, error) {
	state, err := client.Status(ctx)
	if err != nil {
		return cage.GateStatus{}, errGuestVPNLatencyUnavailable
	}
	return state, s.checkGuestVPNLatencyGate(state, fingerprint)
}

func (s *Server) checkGuestVPNLatencyGate(state cage.GateStatus, fingerprint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.closing || !s.networkOpenLocked(now) || state.Mode != cage.GateOpen || state.Fault || !state.PolicyVerified ||
		!state.Until.After(now) || state.Configuration != fingerprint || !sameLatencyGate(*s.safety.Gate, state) {
		return errGuestVPNLatencyUnavailable
	}
	return nil
}

func sameLatencyGate(before, after cage.GateStatus) bool {
	return before.RunID == after.RunID && before.Epoch == after.Epoch && before.Configuration == after.Configuration
}

func probeGuestVPNLatency(ctx context.Context, client *http.Client, target string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, guestVPNLatencyTimeout)
	defer cancel()
	conn := make(chan time.Time, 1)
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
		select {
		case conn <- time.Now():
		default:
		}
	}}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	finished := time.Now()
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return 0, errors.New("VPN latency target did not return HTTP 204")
	}
	select {
	case start := <-conn:
		// Time only the request and response headers on the established connection.
		return max(1, int(finished.Sub(start).Round(time.Millisecond).Milliseconds())), nil
	default:
		return 0, errors.New("VPN latency target connection was not observed")
	}
}
