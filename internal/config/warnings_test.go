package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWarnings_NonCanonicalPrefix(t *testing.T) {
	cfg := validConfig()
	assert.Empty(t, Warnings(cfg))

	cfg.VIPs[0].Name = "web"
	cfg.VIPs[0].Prefix = "10.1.1.5/28"
	cfg.VIPs = append(cfg.VIPs,
		VIPConfig{Name: "net", Prefix: "10.2.0.0/24"},
		VIPConfig{Name: "v6", Prefix: "2001:db8::1/64"},
		VIPConfig{Name: "host", Prefix: "10.3.0.1/32"},
		VIPConfig{Name: "broken", Prefix: "not-a-prefix"},
	)
	assert.Equal(t, []string{
		`vips[0] "web": prefix 10.1.1.5/28 has host bits set, the announced route is 10.1.1.0/28`,
		`vips[2] "v6": prefix 2001:db8::1/64 has host bits set, the announced route is 2001:db8::/64`,
	}, Warnings(cfg))
}
