package config

import (
	"fmt"
	"net/netip"
)

// Warnings returns remarks about a valid config that deserve the operator's
// attention but do not stop it from loading.
func Warnings(cfg *Config) []string {
	var out []string
	for i := range cfg.VIPs {
		v := &cfg.VIPs[i]
		pfx, err := netip.ParsePrefix(v.Prefix)
		if err != nil {
			continue // Validate reports it
		}
		// Host bits set: the route is announced for the masked prefix. That
		// is legitimate (one VIP entry per address of a shared subnet), but
		// it also is what a mistyped mask looks like.
		if masked := pfx.Masked(); masked != pfx {
			out = append(out, fmt.Sprintf("vips[%d] %q: prefix %s has host bits set, the announced route is %s", i, v.Name, v.Prefix, masked))
		}
	}
	return out
}
