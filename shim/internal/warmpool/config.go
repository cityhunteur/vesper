// Package warmpool implements chroot-confined personalization of pre-booted
// standby Firecracker microVMs (TD-100, roadmap test 4).
package warmpool

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
)

const (
	// MaxConfigureBytes bounds the JSON payload sent to guest CONFIGURE (SEC-08).
	MaxConfigureBytes = 16384
	// EntropyBytes is the exact host entropy seed length injected into each claimed guest (SEC-05).
	EntropyBytes = 64
	// DNSMAC is the fixed MAC address of the guest DNS link eth1 (ADR 0011 §3).
	DNSMAC = "06:00:a9:fe:4e:02"
	// DNSGuestCIDR is the fixed guest address on the DNS link (ADR 0011 §3).
	DNSGuestCIDR = "169.254.78.2/30"
)

var unicastLocalMAC = regexp.MustCompile(`^02:[0-9a-f]{2}:[0-9a-f]{2}:[0-9a-f]{2}:[0-9a-f]{2}:[0-9a-f]{2}$`)

// ConfigureReq is the one-shot JSON payload sent over vsock port 1025 right after
// patching the rootfs drive on a claimed standby microVM.
type ConfigureReq struct {
	EntropyHex      string `json:"entropy_hex"`
	ClockUnixNS     int64  `json:"clock_unix_ns"`
	MAC             string `json:"mac"`
	Addr            string `json:"addr"`
	Gateway         string `json:"gw,omitempty"`
	MTU             int    `json:"mtu"`
	ExpectedSectors uint64 `json:"expected_sectors"`
	DNS             string `json:"dns,omitempty"`
	TestNetFail     bool   `json:"test_net_fail,omitempty"`
}

// Validate checks every field strictly before the guest touches kernel or network state (SEC-05, SEC-08).
func (r *ConfigureReq) Validate() ([]byte, netip.Prefix, netip.Addr, error) {
	ent, err := hex.DecodeString(r.EntropyHex)
	if err != nil || len(ent) != EntropyBytes {
		return nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("entropy_hex must decode to %d bytes", EntropyBytes)
	}
	if r.ClockUnixNS <= 0 {
		return nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("clock_unix_ns must be positive")
	}
	if !unicastLocalMAC.MatchString(r.MAC) {
		return nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("invalid guest MAC %q", r.MAC)
	}
	pfx, err := netip.ParsePrefix(r.Addr)
	if err != nil || !pfx.Addr().Is4() || pfx.Bits() < 1 || pfx.Bits() > 32 {
		return nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("invalid IPv4 addr %q", r.Addr)
	}
	var gw netip.Addr
	if r.Gateway != "" {
		gw, err = netip.ParseAddr(r.Gateway)
		if err != nil || !gw.Is4() {
			return nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("invalid IPv4 gateway %q", r.Gateway)
		}
	}
	if r.MTU < 576 || r.MTU > 65535 {
		return nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("invalid MTU %d", r.MTU)
	}
	if r.ExpectedSectors == 0 {
		return nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("expected_sectors must be positive")
	}
	if r.DNS != "" && r.DNS != DNSGuestCIDR {
		return nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("invalid dns CIDR %q", r.DNS)
	}
	return ent, pfx, gw, nil
}

// DecodeConfigure parses and validates a bounded CONFIGURE JSON payload.
func DecodeConfigure(raw []byte) (ConfigureReq, []byte, netip.Prefix, netip.Addr, error) {
	if len(raw) == 0 || len(raw) > MaxConfigureBytes {
		return ConfigureReq{}, nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("configure payload size %d out of range", len(raw))
	}
	var req ConfigureReq
	if err := json.Unmarshal(raw, &req); err != nil {
		return ConfigureReq{}, nil, netip.Prefix{}, netip.Addr{}, fmt.Errorf("parse configure JSON: %w", err)
	}
	ent, pfx, gw, err := req.Validate()
	if err != nil {
		return ConfigureReq{}, nil, netip.Prefix{}, netip.Addr{}, err
	}
	return req, ent, pfx, gw, nil
}
