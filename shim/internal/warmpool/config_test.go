package warmpool

import (
	"encoding/json"
	"strings"
	"testing"
)

func validConfigureReq() ConfigureReq {
	return ConfigureReq{
		EntropyHex:      strings.Repeat("ab", EntropyBytes),
		ClockUnixNS:     1733400000000000000,
		MAC:             "02:11:22:33:44:55",
		Addr:            "172.17.0.2/16",
		Gateway:         "172.17.0.1",
		MTU:             1500,
		ExpectedSectors: 8388608,
	}
}

func TestDecodeConfigureValid(t *testing.T) {
	req := validConfigureReq()
	req.DNS = DNSGuestCIDR
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	got, ent, pfx, gw, err := DecodeConfigure(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ent) != EntropyBytes || pfx.String() != "172.17.0.2/16" || gw.String() != "172.17.0.1" || got.DNS != DNSGuestCIDR {
		t.Fatalf("unexpected decoded values: %+v %s %s", got, pfx, gw)
	}
}

func TestDecodeConfigureRejectsBadFields(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*ConfigureReq)
	}{
		{"short entropy", func(r *ConfigureReq) { r.EntropyHex = "abcd" }},
		{"zero clock", func(r *ConfigureReq) { r.ClockUnixNS = 0 }},
		{"bad mac prefix", func(r *ConfigureReq) { r.MAC = "06:11:22:33:44:55" }},
		{"bad mac chars", func(r *ConfigureReq) { r.MAC = "02:11:22:33:44:ZZ" }},
		{"ipv6 addr", func(r *ConfigureReq) { r.Addr = "fe80::1/64" }},
		{"bad gw", func(r *ConfigureReq) { r.Gateway = "not-an-ip" }},
		{"small mtu", func(r *ConfigureReq) { r.MTU = 100 }},
		{"zero sectors", func(r *ConfigureReq) { r.ExpectedSectors = 0 }},
		{"bad dns cidr", func(r *ConfigureReq) { r.DNS = "10.0.0.2/24" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validConfigureReq()
			tc.mut(&req)
			raw, _ := json.Marshal(req)
			if _, _, _, _, err := DecodeConfigure(raw); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestDecodeConfigureRejectsOversize(t *testing.T) {
	big := make([]byte, MaxConfigureBytes+1)
	if _, _, _, _, err := DecodeConfigure(big); err == nil {
		t.Fatal("expected error for oversize payload")
	}
}
