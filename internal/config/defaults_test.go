package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVipHostIP(t *testing.T) {
	tests := []struct {
		name   string
		prefix string
		want   string
	}{
		{"IPv4 /32", "10.0.0.1/32", "10.0.0.1"},
		{"IPv4 /24", "10.0.0.0/24", ""},
		{"IPv4 /16", "10.0.0.0/16", ""},
		{"IPv6 /128", "2001:db8::1/128", "2001:db8::1"},
		{"IPv6 /64", "2001:db8::/64", ""},
		{"invalid", "notacidr", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, vipHostIP(tc.prefix))
		})
	}
}

func TestApplyDefaults_API(t *testing.T) {
	t.Run("empty Listen defaults to :59179", func(t *testing.T) {
		cfg := &Config{}
		ApplyDefaults(cfg)
		assert.Equal(t, ":59179", cfg.API.Listen)
	})

	t.Run("explicit Listen preserved", func(t *testing.T) {
		cfg := &Config{API: APIConfig{Listen: "127.0.0.1:59179"}}
		ApplyDefaults(cfg)
		assert.Equal(t, "127.0.0.1:59179", cfg.API.Listen)
	})

	t.Run("server timeouts default", func(t *testing.T) {
		cfg := &Config{}
		ApplyDefaults(cfg)
		assert.Equal(t, 10*time.Second, cfg.API.ReadHeaderTimeout.Duration)
		assert.Equal(t, 30*time.Second, cfg.API.ReadTimeout.Duration)
		assert.Equal(t, 60*time.Second, cfg.API.WriteTimeout.Duration)
		assert.Equal(t, 120*time.Second, cfg.API.IdleTimeout.Duration)
	})

	t.Run("explicit timeouts preserved, zero disables", func(t *testing.T) {
		cfg := &Config{API: APIConfig{
			WriteTimeout: &Duration{Duration: 5 * time.Second},
			IdleTimeout:  &Duration{},
		}}
		ApplyDefaults(cfg)
		assert.Equal(t, 5*time.Second, cfg.API.WriteTimeout.Duration)
		assert.Equal(t, time.Duration(0), cfg.API.IdleTimeout.Duration)
		assert.Equal(t, 10*time.Second, cfg.API.ReadHeaderTimeout.Duration)
	})
}

func TestApplyDefaults_Logging(t *testing.T) {
	t.Run("empty values get defaults", func(t *testing.T) {
		cfg := &Config{}
		ApplyDefaults(cfg)
		assert.Equal(t, "info", cfg.Logging.Level)
		assert.Equal(t, "text", cfg.Logging.Format)
	})

	t.Run("non-empty values preserved", func(t *testing.T) {
		cfg := &Config{
			Logging: LoggingConfig{Level: "debug", Format: "json"},
		}
		ApplyDefaults(cfg)
		assert.Equal(t, "debug", cfg.Logging.Level)
		assert.Equal(t, "json", cfg.Logging.Format)
	})
}

func TestApplyDefaults_BGP(t *testing.T) {
	t.Run("GracefulRestart nil gets true", func(t *testing.T) {
		cfg := &Config{}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.BGP.GracefulRestart)
		assert.True(t, *cfg.BGP.GracefulRestart)
	})

	t.Run("GracefulRestart false preserved", func(t *testing.T) {
		cfg := &Config{BGP: BGPConfig{GracefulRestart: new(false)}}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.BGP.GracefulRestart)
		assert.False(t, *cfg.BGP.GracefulRestart)
	})

	t.Run("listen_port defaults to 179", func(t *testing.T) {
		cfg := &Config{}
		ApplyDefaults(cfg)
		assert.Equal(t, 179, cfg.BGP.ListenPort)
	})

	t.Run("listen_port preserved when set", func(t *testing.T) {
		cfg := &Config{BGP: BGPConfig{ListenPort: 1179}}
		ApplyDefaults(cfg)
		assert.Equal(t, 1179, cfg.BGP.ListenPort)
	})

	t.Run("listen_port -1 preserved (disabled)", func(t *testing.T) {
		cfg := &Config{BGP: BGPConfig{ListenPort: -1}}
		ApplyDefaults(cfg)
		assert.Equal(t, -1, cfg.BGP.ListenPort)
	})

	t.Run("gobgp api listen defaults when enabled", func(t *testing.T) {
		cfg := &Config{
			BGP: BGPConfig{
				GoBGPAPI: GoBGPAPIConfig{Enabled: true},
			},
		}
		ApplyDefaults(cfg)
		assert.Equal(t, DefaultGoBGPAPIListen, cfg.BGP.GoBGPAPI.Listen)
	})

	t.Run("gobgp api listen preserved when set", func(t *testing.T) {
		cfg := &Config{
			BGP: BGPConfig{
				GoBGPAPI: GoBGPAPIConfig{
					Enabled: true,
					Listen:  "127.0.0.1:15051",
				},
			},
		}
		ApplyDefaults(cfg)
		assert.Equal(t, "127.0.0.1:15051", cfg.BGP.GoBGPAPI.Listen)
	})

	t.Run("neighbor Port defaults to 179", func(t *testing.T) {
		cfg := &Config{
			BGP: BGPConfig{
				Neighbors: []NeighborConfig{{Name: "n1"}},
			},
		}
		ApplyDefaults(cfg)
		assert.Equal(t, uint16(179), cfg.BGP.Neighbors[0].Port)
	})

	t.Run("neighbor Port preserved when set", func(t *testing.T) {
		cfg := &Config{
			BGP: BGPConfig{
				Neighbors: []NeighborConfig{{Name: "n1", Port: 1179}},
			},
		}
		ApplyDefaults(cfg)
		assert.Equal(t, uint16(1179), cfg.BGP.Neighbors[0].Port)
	})

	t.Run("neighbor Required nil gets true", func(t *testing.T) {
		cfg := &Config{
			BGP: BGPConfig{
				Neighbors: []NeighborConfig{{Name: "n1"}},
			},
		}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.BGP.Neighbors[0].Required)
		assert.True(t, *cfg.BGP.Neighbors[0].Required)
	})

	t.Run("neighbor Required false preserved", func(t *testing.T) {
		cfg := &Config{
			BGP: BGPConfig{
				Neighbors: []NeighborConfig{{Name: "n1", Required: new(false)}},
			},
		}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.BGP.Neighbors[0].Required)
		assert.False(t, *cfg.BGP.Neighbors[0].Required)
	})

	t.Run("neighbor local_address preserved when set", func(t *testing.T) {
		cfg := &Config{
			BGP: BGPConfig{
				Neighbors: []NeighborConfig{{Name: "n1", LocalAddress: "127.0.0.1"}},
			},
		}
		ApplyDefaults(cfg)
		assert.Equal(t, "127.0.0.1", cfg.BGP.Neighbors[0].LocalAddress)
	})
}

// makeVIPWithHTTP returns a minimal Config with a single VIP using an HTTP check.
func makeVIPWithHTTP(h HTTPCheckConfig, prefix string) *Config {
	return &Config{
		VIPs: []VIPConfig{{
			Name:   "v",
			Prefix: prefix,
			Check:  CheckConfig{Type: CheckTypeHTTP, HTTP: &h},
		}},
	}
}

func TestApplyDefaults_CheckCommon(t *testing.T) {
	t.Run("Interval defaults to 1s", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, 1*time.Second, cfg.VIPs[0].Check.Interval.Duration)
	})

	t.Run("Interval preserved", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		cfg.VIPs[0].Check.Interval = &Duration{Duration: 5 * time.Second}
		ApplyDefaults(cfg)
		assert.Equal(t, 5*time.Second, cfg.VIPs[0].Check.Interval.Duration)
	})

	t.Run("Timeout defaults to 100ms", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, 100*time.Millisecond, cfg.VIPs[0].Check.Timeout.Duration)
	})

	t.Run("Timeout preserved", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		cfg.VIPs[0].Check.Timeout = &Duration{Duration: 500 * time.Millisecond}
		ApplyDefaults(cfg)
		assert.Equal(t, 500*time.Millisecond, cfg.VIPs[0].Check.Timeout.Duration)
	})

	t.Run("Rise defaults to 1", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, 1, *cfg.VIPs[0].Check.Rise)
	})

	t.Run("Rise preserved", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		cfg.VIPs[0].Check.Rise = new(5)
		ApplyDefaults(cfg)
		assert.Equal(t, 5, *cfg.VIPs[0].Check.Rise)
	})

	t.Run("Fall defaults to 3", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, 3, *cfg.VIPs[0].Check.Fall)
	})

	t.Run("Fall preserved", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		cfg.VIPs[0].Check.Fall = new(2)
		ApplyDefaults(cfg)
		assert.Equal(t, 2, *cfg.VIPs[0].Check.Fall)
	})
}

func TestApplyDefaults_HTTPCheck(t *testing.T) {
	t.Run("URL defaults to /", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "/", cfg.VIPs[0].Check.HTTP.URL)
	})

	t.Run("URL preserved", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/api/health"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "/api/health", cfg.VIPs[0].Check.HTTP.URL)
	})

	t.Run("Proto defaults to http", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "http", cfg.VIPs[0].Check.HTTP.Proto)
	})

	t.Run("Port defaults to 80 for http", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, uint16(80), cfg.VIPs[0].Check.HTTP.Port)
	})

	t.Run("Port defaults to 443 for https", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/", Proto: "https"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, uint16(443), cfg.VIPs[0].Check.HTTP.Port)
	})

	t.Run("Port preserved", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/", Port: 8080}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, uint16(8080), cfg.VIPs[0].Check.HTTP.Port)
	})

	t.Run("Method defaults to GET", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "GET", cfg.VIPs[0].Check.HTTP.Method)
	})

	t.Run("Method preserved", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/", Method: "HEAD"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "HEAD", cfg.VIPs[0].Check.HTTP.Method)
	})

	t.Run("ResponseCodes defaults to [200]", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, []int{200}, cfg.VIPs[0].Check.HTTP.ResponseCodes)
	})

	t.Run("ResponseCodes preserved", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/", ResponseCodes: []int{200, 204}}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, []int{200, 204}, cfg.VIPs[0].Check.HTTP.ResponseCodes)
	})

	t.Run("User-Agent header set", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "pathosd-check/1.0", cfg.VIPs[0].Check.HTTP.Headers["User-Agent"])
	})

	t.Run("User-Agent preserved when set", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:     "/",
			Headers: map[string]string{"User-Agent": "my-agent/2.0"},
		}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "my-agent/2.0", cfg.VIPs[0].Check.HTTP.Headers["User-Agent"])
	})

	t.Run("lowercase host header wins over full URL and is canonicalised", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:     "http://b.example/health",
			Headers: map[string]string{"host": "a.example", "x-custom": "1"},
		}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP.Headers
		assert.Equal(t, "a.example", h["Host"])
		_, lower := h["host"]
		assert.False(t, lower, "only the canonical key must remain")
		assert.Equal(t, "1", h["X-Custom"])
	})

	t.Run("Accept header set when ResponseJQ non-empty", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/", ResponseJQ: ".status"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "application/json", cfg.VIPs[0].Check.HTTP.Headers["Accept"])
	})

	t.Run("Accept header not set when ResponseJQ empty", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		_, hasAccept := cfg.VIPs[0].Check.HTTP.Headers["Accept"]
		assert.False(t, hasAccept)
	})

	t.Run("Accept preserved when ResponseJQ set", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:        "/",
			ResponseJQ: ".status",
			Headers:    map[string]string{"Accept": "application/vnd.api+json"},
		}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "application/vnd.api+json", cfg.VIPs[0].Check.HTTP.Headers["Accept"])
	})
}

func TestApplyDefaults_HTTPCheck_FullURL(t *testing.T) {
	t.Run("https full URL derives proto and Host header and rewrites path", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "https://example.com/healthz"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		assert.Equal(t, "https", h.Proto)
		assert.Equal(t, "/healthz", h.URL)
		assert.Equal(t, "example.com", h.Headers["Host"])
		assert.Equal(t, uint16(443), h.Port)
		// TLSServerName auto-defaults: host is VIP IP, URL hostname differs
		assert.Equal(t, "example.com", h.TLSServerName)
	})

	t.Run("http full URL sets Host header, no TLSServerName", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "http://myhost.local/check"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		assert.Equal(t, "http", h.Proto)
		assert.Equal(t, "/check", h.URL)
		assert.Equal(t, "myhost.local", h.Headers["Host"])
		assert.Equal(t, uint16(80), h.Port)
		// HTTP — TLSServerName must NOT be set
		assert.Empty(t, h.TLSServerName)
	})

	t.Run("full URL preserves explicit Proto", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "https://example.com/healthz", Proto: "http"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "http", cfg.VIPs[0].Check.HTTP.Proto)
	})

	t.Run("full URL preserves explicit Host header", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:     "https://example.com/healthz",
			Headers: map[string]string{"Host": "override.local"},
		}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "override.local", cfg.VIPs[0].Check.HTTP.Headers["Host"])
	})

	t.Run("full URL with non-default port sets Port and Host header, connects to VIP IP", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "http://localhost:9428/health"}, "203.0.113.1/32")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		assert.Equal(t, "http", h.Proto)
		assert.Equal(t, "/health", h.URL)
		assert.Equal(t, "203.0.113.1", h.Host) // connects to VIP, not localhost
		assert.Equal(t, uint16(9428), h.Port)
		assert.Equal(t, "localhost:9428", h.Headers["Host"])
		assert.Empty(t, h.TLSServerName) // HTTP — no SNI
	})

	t.Run("full URL without explicit port uses proto default port, connects to VIP IP", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "http://localhost/health"}, "203.0.113.1/32")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		assert.Equal(t, "203.0.113.1", h.Host) // connects to VIP, not localhost
		assert.Equal(t, uint16(80), h.Port)
		assert.Empty(t, h.TLSServerName) // HTTP — no SNI
	})

	t.Run("full URL host does not override VIP IP for /32", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "http://localhost:8080/check"}, "10.10.1.5/32")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		// Connection goes to VIP IP, not URL hostname
		assert.Equal(t, "10.10.1.5", h.Host)
		assert.Equal(t, uint16(8080), h.Port)
	})

	t.Run("proxy mode defaults host to URL hostname and skips TLSServerName", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:   "https://example.com/healthz",
			Proxy: "http://proxy.example:3128",
		}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		// Origin is the URL hostname the proxy fetches, not the VIP IP.
		assert.Equal(t, "example.com", h.Host)
		assert.Equal(t, "/healthz", h.URL)
		assert.Equal(t, "https", h.Proto)
		assert.Equal(t, uint16(443), h.Port)
		// No curl --resolve semantics in proxy mode: the transport connects to
		// the proxy and the URL hostname drives SNI/verification.
		assert.Empty(t, h.TLSServerName)
	})

	t.Run("proxy mode preserves explicit host override", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:   "https://example.com/healthz",
			Host:  "resolver.example.com",
			Proxy: "http://proxy.example:3128",
		}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "resolver.example.com", cfg.VIPs[0].Check.HTTP.Host)
	})

	t.Run("https full URL with explicit hostname host auto-sets TLSServerName", func(t *testing.T) {
		// Simulates k8s: url=https://web.example.test/healthz, host=nginx-tls.svc.cluster.local
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:  "https://web.example.test/healthz",
			Host: "nginx-tls.svc.cluster.local",
		}, "10.100.5.0/24")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		assert.Equal(t, "nginx-tls.svc.cluster.local", h.Host)
		assert.Equal(t, "web.example.test", h.TLSServerName)
	})

	t.Run("https full URL where host matches URL hostname does not set TLSServerName", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:  "https://example.com/healthz",
			Host: "example.com",
		}, "10.100.5.0/24")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		assert.Equal(t, "example.com", h.Host)
		assert.Empty(t, h.TLSServerName) // same host — TLS works normally
	})

	t.Run("explicit TLSServerName is preserved and not overridden", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{
			URL:           "https://web.example.test/healthz",
			Host:          "nginx-tls.svc.cluster.local",
			TLSServerName: "custom.override.test",
		}, "10.100.5.0/24")
		ApplyDefaults(cfg)
		h := cfg.VIPs[0].Check.HTTP
		assert.Equal(t, "custom.override.test", h.TLSServerName)
	})
}

func TestApplyDefaults_HTTPCheck_VIPHost(t *testing.T) {
	t.Run("/32 prefix - Host derived from VIP IP", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.10.1.5/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "10.10.1.5", cfg.VIPs[0].Check.HTTP.Host)
	})

	t.Run("/128 prefix - Host derived from VIP IP", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "2001:db8::1/128")
		ApplyDefaults(cfg)
		assert.Equal(t, "2001:db8::1", cfg.VIPs[0].Check.HTTP.Host)
	})

	t.Run("/24 prefix - Host stays empty", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/"}, "10.10.1.0/24")
		ApplyDefaults(cfg)
		assert.Equal(t, "", cfg.VIPs[0].Check.HTTP.Host)
	})

	t.Run("explicit Host preserved for /32", func(t *testing.T) {
		cfg := makeVIPWithHTTP(HTTPCheckConfig{URL: "/", Host: "explicit.host"}, "10.10.1.5/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "explicit.host", cfg.VIPs[0].Check.HTTP.Host)
	})
}

func TestApplyDefaults_HTTPCheck_NilConfig(t *testing.T) {
	t.Run("nil HTTP gets initialized", func(t *testing.T) {
		cfg := &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: "10.0.0.1/32",
				Check:  CheckConfig{Type: CheckTypeHTTP},
			}},
		}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Check.HTTP)
		assert.Equal(t, "/", cfg.VIPs[0].Check.HTTP.URL)
	})
}

func TestApplyDefaults_DNSCheck(t *testing.T) {
	makeDNS := func(d DNSCheckConfig, prefix string) *Config {
		return &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: prefix,
				Check:  CheckConfig{Type: CheckTypeDNS, DNS: &d},
			}},
		}
	}

	t.Run("Port defaults to 53", func(t *testing.T) {
		cfg := makeDNS(DNSCheckConfig{Names: []string{"example.com"}}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, uint16(53), cfg.VIPs[0].Check.DNS.Port)
	})

	t.Run("Port preserved", func(t *testing.T) {
		cfg := makeDNS(DNSCheckConfig{Names: []string{"example.com"}, Port: 5353}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, uint16(5353), cfg.VIPs[0].Check.DNS.Port)
	})

	t.Run("QueryType defaults to A", func(t *testing.T) {
		cfg := makeDNS(DNSCheckConfig{Names: []string{"example.com"}}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "A", cfg.VIPs[0].Check.DNS.QueryType)
	})

	t.Run("QueryType preserved", func(t *testing.T) {
		cfg := makeDNS(DNSCheckConfig{Names: []string{"example.com"}, QueryType: "AAAA"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "AAAA", cfg.VIPs[0].Check.DNS.QueryType)
	})

	t.Run("QueryType normalised to upper case", func(t *testing.T) {
		cfg := makeDNS(DNSCheckConfig{Names: []string{"example.com"}, QueryType: "aaaa"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "AAAA", cfg.VIPs[0].Check.DNS.QueryType)
	})

	t.Run("Resolver defaults to VIP IP for /32", func(t *testing.T) {
		cfg := makeDNS(DNSCheckConfig{Names: []string{"example.com"}}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "10.0.0.1", cfg.VIPs[0].Check.DNS.Resolver)
	})

	t.Run("Resolver empty for /24", func(t *testing.T) {
		cfg := makeDNS(DNSCheckConfig{Names: []string{"example.com"}}, "10.0.0.0/24")
		ApplyDefaults(cfg)
		assert.Equal(t, "", cfg.VIPs[0].Check.DNS.Resolver)
	})

	t.Run("Resolver preserved", func(t *testing.T) {
		cfg := makeDNS(DNSCheckConfig{Names: []string{"example.com"}, Resolver: "8.8.8.8"}, "10.0.0.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "8.8.8.8", cfg.VIPs[0].Check.DNS.Resolver)
	})

	t.Run("nil DNS gets initialized", func(t *testing.T) {
		cfg := &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: "10.0.0.1/32",
				Check:  CheckConfig{Type: CheckTypeDNS},
			}},
		}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Check.DNS)
		assert.Equal(t, uint16(53), cfg.VIPs[0].Check.DNS.Port)
	})
}

func TestApplyDefaults_PingCheck(t *testing.T) {
	makePing := func(p PingCheckConfig) *Config {
		return &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: "10.0.0.1/32",
				Check:  CheckConfig{Type: CheckTypePing, Ping: &p},
			}},
		}
	}

	t.Run("Count defaults to 1", func(t *testing.T) {
		cfg := makePing(PingCheckConfig{})
		ApplyDefaults(cfg)
		assert.Equal(t, 1, cfg.VIPs[0].Check.Ping.Count)
	})

	t.Run("Count preserved", func(t *testing.T) {
		cfg := makePing(PingCheckConfig{Count: 5})
		ApplyDefaults(cfg)
		assert.Equal(t, 5, cfg.VIPs[0].Check.Ping.Count)
	})

	t.Run("DstIP defaults to VIP IP for /32", func(t *testing.T) {
		cfg := makePing(PingCheckConfig{})
		ApplyDefaults(cfg)
		assert.Equal(t, "10.0.0.1", cfg.VIPs[0].Check.Ping.DstIP)
	})

	t.Run("DstIP defaults to VIP IP for /128", func(t *testing.T) {
		cfg := makePing(PingCheckConfig{})
		cfg.VIPs[0].Prefix = "2001:db8::1/128"
		ApplyDefaults(cfg)
		assert.Equal(t, "2001:db8::1", cfg.VIPs[0].Check.Ping.DstIP)
	})

	t.Run("DstIP empty for /24", func(t *testing.T) {
		cfg := makePing(PingCheckConfig{})
		cfg.VIPs[0].Prefix = "10.0.0.0/24"
		ApplyDefaults(cfg)
		assert.Equal(t, "", cfg.VIPs[0].Check.Ping.DstIP)
	})

	t.Run("DstIP preserved", func(t *testing.T) {
		cfg := makePing(PingCheckConfig{DstIP: "192.0.2.1"})
		ApplyDefaults(cfg)
		assert.Equal(t, "192.0.2.1", cfg.VIPs[0].Check.Ping.DstIP)
	})

	t.Run("nil Ping gets initialized", func(t *testing.T) {
		cfg := &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: "10.0.0.1/32",
				Check:  CheckConfig{Type: CheckTypePing},
			}},
		}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Check.Ping)
		assert.Equal(t, 1, cfg.VIPs[0].Check.Ping.Count)
	})

	t.Run("Privileged defaults to false", func(t *testing.T) {
		cfg := makePing(PingCheckConfig{})
		ApplyDefaults(cfg)
		assert.False(t, cfg.VIPs[0].Check.Ping.Privileged)
	})

	t.Run("Privileged preserved when true", func(t *testing.T) {
		cfg := makePing(PingCheckConfig{Privileged: true})
		ApplyDefaults(cfg)
		assert.True(t, cfg.VIPs[0].Check.Ping.Privileged)
	})
}

func TestApplyDefaults_KafkaCheck(t *testing.T) {
	cfg := &Config{VIPs: []VIPConfig{{
		Name: "v", Prefix: "203.0.113.1/32",
		Check: CheckConfig{Type: CheckTypeKafka, Kafka: &KafkaCheckConfig{}},
	}}}
	ApplyDefaults(cfg)
	k := cfg.VIPs[0].Check.Kafka
	assert.Equal(t, "203.0.113.1", k.Host)
	assert.Equal(t, uint16(9092), k.Port)
	assert.Equal(t, "pathosd", k.ClientID)
	assert.Equal(t, 1, k.MinBrokers)
	assert.Nil(t, k.SASL)

	cfg.VIPs[0].Check.Kafka = &KafkaCheckConfig{Host: "broker.example", Port: 9093, ClientID: "x", MinBrokers: 3}
	ApplyDefaults(cfg)
	assert.Equal(t, &KafkaCheckConfig{Host: "broker.example", Port: 9093, ClientID: "x", MinBrokers: 3}, cfg.VIPs[0].Check.Kafka)
}

func TestApplyDefaults_MongoDBCheck(t *testing.T) {
	cfg := &Config{VIPs: []VIPConfig{{
		Name: "v", Prefix: "203.0.113.1/32",
		Check: CheckConfig{Type: CheckTypeMongoDB},
	}}}
	ApplyDefaults(cfg)
	m := cfg.VIPs[0].Check.MongoDB
	require.NotNil(t, m)
	assert.Equal(t, "203.0.113.1", m.Host)
	assert.Equal(t, uint16(27017), m.Port)
	assert.Equal(t, MongoDBNodeStateAny, m.NodeState)
	assert.Empty(t, m.AuthSource, "auth_source stays empty without a user")

	cfg.VIPs[0].Check.MongoDB = &MongoDBCheckConfig{User: "u", Password: "p"}
	ApplyDefaults(cfg)
	assert.Equal(t, "admin", cfg.VIPs[0].Check.MongoDB.AuthSource)

	custom := MongoDBCheckConfig{Host: "db.example", Port: 27018, User: "u", Password: "p", AuthSource: "ops", NodeState: MongoDBNodeStateSecondary, ReplicaSet: "rs0"}
	cfg.VIPs[0].Check.MongoDB = &custom
	want := custom
	ApplyDefaults(cfg)
	assert.Equal(t, &want, cfg.VIPs[0].Check.MongoDB)
}

func TestApplyDefaults_SQLCheck(t *testing.T) {
	mk := func(driver string) *Config {
		return &Config{VIPs: []VIPConfig{{
			Name: "v", Prefix: "203.0.113.1/32",
			Check: CheckConfig{Type: CheckTypeSQL, SQL: &SQLCheckConfig{Driver: driver, User: "u"}},
		}}}
	}
	cfg := mk(SQLDriverMySQL)
	ApplyDefaults(cfg)
	s := cfg.VIPs[0].Check.SQL
	assert.Equal(t, "203.0.113.1", s.Host)
	assert.Equal(t, uint16(3306), s.Port)
	assert.Equal(t, []SQLQueryConfig{{SQL: "SELECT 1"}}, s.Queries)
	assert.Equal(t, 100, s.MaxRows)
	assert.Equal(t, "q1", s.Queries[0].EffectiveName(0))

	cfg = mk(SQLDriverPostgres)
	cfg.VIPs[0].Check.SQL.Port = 15432
	cfg.VIPs[0].Check.SQL.Queries = []SQLQueryConfig{{Name: "x", SQL: "SELECT 2"}}
	ApplyDefaults(cfg)
	assert.Equal(t, uint16(15432), cfg.VIPs[0].Check.SQL.Port)
	assert.Equal(t, "x", cfg.VIPs[0].Check.SQL.Queries[0].EffectiveName(0))
	ApplyDefaults(mk(SQLDriverPostgres))
	assert.Equal(t, uint16(5432), func() uint16 { c := mk(SQLDriverPostgres); ApplyDefaults(c); return c.VIPs[0].Check.SQL.Port }())
}

func TestApplyDefaults_ListenCheck(t *testing.T) {
	cfg := &Config{VIPs: []VIPConfig{{
		Name: "v", Prefix: "203.0.113.1/32",
		Check: CheckConfig{Type: CheckTypeListen, Listen: &ListenCheckConfig{Proto: "udp", Port: 4739}},
	}}}
	ApplyDefaults(cfg)
	assert.Equal(t, "203.0.113.1", cfg.VIPs[0].Check.Listen.Host)
	assert.Equal(t, "/proc", cfg.Paths.Procfs)
	assert.Equal(t, "/proc", cfg.VIPs[0].Check.Listen.Procfs, "procfs propagated from paths")

	cfg.Paths.Procfs = "/host/proc"
	cfg.VIPs[0].Check.Listen.Procfs = ""
	ApplyDefaults(cfg)
	assert.Equal(t, "/host/proc", cfg.VIPs[0].Check.Listen.Procfs)

	cfg.VIPs[0].Prefix = "203.0.113.0/24"
	cfg.VIPs[0].Check.Listen.Host = ""
	ApplyDefaults(cfg)
	assert.Equal(t, "", cfg.VIPs[0].Check.Listen.Host)
}

func TestApplyDefaults_UDPCheck(t *testing.T) {
	makeUDP := func(u UDPCheckConfig, prefix string) *Config {
		return &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: prefix,
				Check:  CheckConfig{Type: CheckTypeUDP, UDP: &u},
			}},
		}
	}

	t.Run("Host defaults to VIP IP for /32", func(t *testing.T) {
		cfg := makeUDP(UDPCheckConfig{Port: 514}, "203.0.113.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "203.0.113.1", cfg.VIPs[0].Check.UDP.Host)
	})

	t.Run("Host empty for /24", func(t *testing.T) {
		cfg := makeUDP(UDPCheckConfig{Port: 514}, "203.0.113.0/24")
		ApplyDefaults(cfg)
		assert.Equal(t, "", cfg.VIPs[0].Check.UDP.Host)
	})

	t.Run("Host preserved", func(t *testing.T) {
		cfg := makeUDP(UDPCheckConfig{Host: "10.0.0.1", Port: 514}, "203.0.113.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "10.0.0.1", cfg.VIPs[0].Check.UDP.Host)
	})

	t.Run("Payload defaults to single null byte", func(t *testing.T) {
		cfg := makeUDP(UDPCheckConfig{Port: 514}, "203.0.113.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "\x00", cfg.VIPs[0].Check.UDP.Payload)
	})

	t.Run("Payload preserved", func(t *testing.T) {
		cfg := makeUDP(UDPCheckConfig{Port: 514, Payload: "\x01\x02"}, "203.0.113.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "\x01\x02", cfg.VIPs[0].Check.UDP.Payload)
	})

	t.Run("nil UDP gets initialized", func(t *testing.T) {
		cfg := &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: "203.0.113.1/32",
				Check:  CheckConfig{Type: CheckTypeUDP},
			}},
		}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Check.UDP)
		assert.Equal(t, "203.0.113.1", cfg.VIPs[0].Check.UDP.Host)
	})
}

func TestApplyDefaults_TCPCheck(t *testing.T) {
	makeTCP := func(tc TCPCheckConfig, prefix string) *Config {
		return &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: prefix,
				Check:  CheckConfig{Type: CheckTypeTCP, TCP: &tc},
			}},
		}
	}

	t.Run("Host defaults to VIP IP for /32", func(t *testing.T) {
		cfg := makeTCP(TCPCheckConfig{Port: 8080}, "203.0.113.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "203.0.113.1", cfg.VIPs[0].Check.TCP.Host)
	})

	t.Run("Host empty for /24", func(t *testing.T) {
		cfg := makeTCP(TCPCheckConfig{Port: 8080}, "203.0.113.0/24")
		ApplyDefaults(cfg)
		assert.Equal(t, "", cfg.VIPs[0].Check.TCP.Host)
	})

	t.Run("Host preserved", func(t *testing.T) {
		cfg := makeTCP(TCPCheckConfig{Host: "10.0.0.1", Port: 8080}, "203.0.113.1/32")
		ApplyDefaults(cfg)
		assert.Equal(t, "10.0.0.1", cfg.VIPs[0].Check.TCP.Host)
	})

	t.Run("nil TCP gets initialized", func(t *testing.T) {
		cfg := &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: "203.0.113.1/32",
				Check:  CheckConfig{Type: CheckTypeTCP},
			}},
		}
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Check.TCP)
		assert.Equal(t, "203.0.113.1", cfg.VIPs[0].Check.TCP.Host)
	})
}

func TestApplyDefaults_OTel(t *testing.T) {
	t.Run("defaults applied when empty", func(t *testing.T) {
		cfg := &Config{}
		ApplyDefaults(cfg)
		assert.Equal(t, "pathosd", cfg.OTel.ServiceName)
		require.NotNil(t, cfg.OTel.Enabled)
		assert.True(t, *cfg.OTel.Enabled)
		require.NotNil(t, cfg.OTel.Traces.Enabled)
		assert.True(t, *cfg.OTel.Traces.Enabled)
		require.NotNil(t, cfg.OTel.Metrics.Enabled)
		assert.True(t, *cfg.OTel.Metrics.Enabled)
		require.NotNil(t, cfg.OTel.Logs.Enabled)
		assert.True(t, *cfg.OTel.Logs.Enabled)
	})

	t.Run("existing values preserved", func(t *testing.T) {
		cfg := &Config{
			OTel: OTelConfig{
				ServiceName: "my-pathosd",
			},
		}
		ApplyDefaults(cfg)
		assert.Equal(t, "my-pathosd", cfg.OTel.ServiceName)
	})
}

func TestApplyDefaults_Policy(t *testing.T) {
	makePolicy := func(p PolicyConfig) *Config {
		return &Config{
			VIPs: []VIPConfig{{
				Name:   "v",
				Prefix: "10.0.0.1/32",
				Check:  CheckConfig{Type: CheckTypeHTTP, HTTP: &HTTPCheckConfig{URL: "/"}},
				Policy: p,
			}},
		}
	}

	t.Run("FailAction defaults to lower_priority", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{})
		ApplyDefaults(cfg)
		assert.Equal(t, "lower_priority", cfg.VIPs[0].Policy.FailAction)
	})

	t.Run("FailAction preserved", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{FailAction: "withdraw"})
		ApplyDefaults(cfg)
		assert.Equal(t, "withdraw", cfg.VIPs[0].Policy.FailAction)
	})

	t.Run("LowerPriority auto-created for lower_priority action", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{})
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Policy.LowerPriority)
	})

	t.Run("LowerPriority auto-created for withdraw action too", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{FailAction: "withdraw"})
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Policy.LowerPriority)
	})

	t.Run("ASPathPrepend defaults to 6", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{})
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Policy.LowerPriority.ASPathPrepend)
		assert.Equal(t, 6, *cfg.VIPs[0].Policy.LowerPriority.ASPathPrepend)
	})

	t.Run("ASPathPrepend preserved", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{
			LowerPriority: &LowerPriorityConfig{ASPathPrepend: new(3)},
		})
		ApplyDefaults(cfg)
		assert.Equal(t, 3, *cfg.VIPs[0].Policy.LowerPriority.ASPathPrepend)
	})

	t.Run("ASPathPrepend defaults to 6 for withdraw action as well", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{FailAction: "withdraw"})
		ApplyDefaults(cfg)
		assert.NotNil(t, cfg.VIPs[0].Policy.LowerPriority)
		assert.NotNil(t, cfg.VIPs[0].Policy.LowerPriority.ASPathPrepend)
		assert.Equal(t, 6, *cfg.VIPs[0].Policy.LowerPriority.ASPathPrepend)
	})

	t.Run("Announce auto-created with zero prepend", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{})
		ApplyDefaults(cfg)
		require.NotNil(t, cfg.VIPs[0].Policy.Announce)
		require.NotNil(t, cfg.VIPs[0].Policy.Announce.ASPathPrepend)
		assert.Equal(t, 0, *cfg.VIPs[0].Policy.Announce.ASPathPrepend)
		assert.Empty(t, cfg.VIPs[0].Policy.Announce.Communities)
	})

	t.Run("Announce preserved", func(t *testing.T) {
		cfg := makePolicy(PolicyConfig{
			Announce: &AnnounceConfig{ASPathPrepend: new(4), Communities: []string{"65535:100"}},
		})
		ApplyDefaults(cfg)
		assert.Equal(t, 4, *cfg.VIPs[0].Policy.Announce.ASPathPrepend)
		assert.Equal(t, []string{"65535:100"}, cfg.VIPs[0].Policy.Announce.Communities)
	})
}
