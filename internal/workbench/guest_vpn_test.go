package workbench

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGuestVPNViewContainsNoBridgeCredentials(t *testing.T) {
	view := guestVPNView{Supported: true, guestVPNRequest: guestVPNRequest{
		Enabled: true, Device: "vpn0", GatewayHost: "vpn.example.org", GatewayPort: 10443, CountryCode: "SG",
	}}
	body, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"supported":true`, `"enabled":true`, `"country_code":"SG"`, `"gateway_port":10443`} {
		if !strings.Contains(string(body), field) {
			t.Fatalf("VPN API is missing %s: %s", field, body)
		}
	}
	if strings.Contains(string(body), "token") || strings.Contains(string(body), "host_port") {
		t.Fatalf("VPN API exposed private bridge fields: %s", body)
	}
}

func TestGuestVPNGatewayRejectsPrivateBootstrap(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "192.168.1.2", "169.254.169.254", "100.64.0.1"} {
		if _, err := publicVPNGateway(t.Context(), host, 10443); err == nil {
			t.Errorf("allowed private VPN gateway %s", host)
		}
	}
}
