package config

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultGoBGPAPIListen is the default gRPC listen address for the embedded GoBGP API.
const DefaultGoBGPAPIListen = "127.0.0.1:50051"

// ApplyDefaults fills in zero-value fields with sensible defaults.
func ApplyDefaults(cfg *Config) {
	if cfg.API.Listen == "" {
		cfg.API.Listen = ":59179"
	}
	if cfg.API.ReadHeaderTimeout == nil {
		cfg.API.ReadHeaderTimeout = &Duration{Duration: 10 * time.Second}
	}
	if cfg.API.ReadTimeout == nil {
		cfg.API.ReadTimeout = &Duration{Duration: 30 * time.Second}
	}
	if cfg.API.WriteTimeout == nil {
		cfg.API.WriteTimeout = &Duration{Duration: 60 * time.Second}
	}
	if cfg.API.IdleTimeout == nil {
		cfg.API.IdleTimeout = &Duration{Duration: 120 * time.Second}
	}

	if cfg.Logging.Level == "" {
		cfg.Logging.Level = "info"
	}
	if cfg.Logging.Format == "" {
		cfg.Logging.Format = "text"
	}

	if cfg.BGP.GracefulRestart == nil {
		cfg.BGP.GracefulRestart = new(true)
	}
	if cfg.BGP.ListenPort == 0 {
		cfg.BGP.ListenPort = 179
	}
	if cfg.BGP.GoBGPAPI.Enabled && cfg.BGP.GoBGPAPI.Listen == "" {
		cfg.BGP.GoBGPAPI.Listen = DefaultGoBGPAPIListen
	}

	for i := range cfg.BGP.Neighbors {
		n := &cfg.BGP.Neighbors[i]
		if n.Port == 0 {
			n.Port = 179
		}
		if n.Required == nil {
			n.Required = new(true)
		}
	}

	applyPathsDefaults(&cfg.Paths)

	for i := range cfg.VIPs {
		v := &cfg.VIPs[i]

		if len(v.Checks) == 0 && v.Check.Type == "" {
			continue // validation reports the missing check
		}
		for _, c := range v.CheckList() {
			applyCheckDefaults(c, v.Prefix)
			if c.Listen != nil && c.Listen.Procfs == "" {
				c.Listen.Procfs = cfg.Paths.Procfs
			}
		}
		if v.ChecksPolicy == "" {
			v.ChecksPolicy = ChecksPolicyAll
		}
		applyPolicyDefaults(&v.Policy)
	}

	applyOTelDefaults(&cfg.OTel)
}

func applySQLDefaults(s *SQLCheckConfig, vipPrefix string) {
	if s.Host == "" {
		s.Host = vipHostIP(vipPrefix)
	}
	if s.Port == 0 {
		switch s.Driver {
		case SQLDriverMySQL:
			s.Port = 3306
		case SQLDriverPostgres:
			s.Port = 5432
		}
	}
	if len(s.Queries) == 0 {
		s.Queries = []SQLQueryConfig{{SQL: "SELECT 1"}}
	}
	if s.MaxRows == 0 {
		s.MaxRows = 100
	}
}

func applyMongoDBDefaults(m *MongoDBCheckConfig, vipPrefix string) {
	if m.Host == "" {
		m.Host = vipHostIP(vipPrefix)
	}
	if m.Port == 0 {
		m.Port = 27017
	}
	if m.User != "" && m.AuthSource == "" {
		m.AuthSource = "admin"
	}
	if m.NodeState == "" {
		m.NodeState = MongoDBNodeStateAny
	}
}

func applyKafkaDefaults(k *KafkaCheckConfig, vipPrefix string) {
	if k.Host == "" {
		k.Host = vipHostIP(vipPrefix)
	}
	if k.Port == 0 {
		k.Port = 9092
	}
	if k.ClientID == "" {
		k.ClientID = "pathosd"
	}
	if k.MinBrokers == 0 {
		k.MinBrokers = 1
	}
}

func applyPathsDefaults(p *PathsConfig) {
	if p.Procfs == "" {
		p.Procfs = "/proc"
	}
}

func applyOTelDefaults(o *OTelConfig) {
	if o.Enabled == nil {
		enabled := true
		o.Enabled = &enabled
	}
	if o.ServiceName == "" {
		o.ServiceName = "pathosd"
	}
	for _, s := range []*OTelSignalConfig{&o.Traces, &o.Metrics, &o.Logs} {
		if s.Enabled == nil {
			enabled := true
			s.Enabled = &enabled
		}
	}
}

// vipHostIP extracts the host IP from a /32 or /128 prefix, or "" otherwise.
func vipHostIP(prefix string) string {
	ip, ipNet, err := net.ParseCIDR(prefix)
	if err != nil {
		return ""
	}
	ones, bits := ipNet.Mask.Size()
	if (bits == 32 && ones == 32) || (bits == 128 && ones == 128) {
		return ip.String()
	}
	return ""
}

func applyCheckDefaults(c *CheckConfig, vipPrefix string) {
	if c.Interval == nil {
		c.Interval = &Duration{Duration: 1 * time.Second}
	}
	if c.Timeout == nil {
		c.Timeout = &Duration{Duration: 100 * time.Millisecond}
	}
	if c.Rise == nil {
		c.Rise = new(1)
	}
	if c.Fall == nil {
		c.Fall = new(3)
	}

	switch c.Type {
	case CheckTypeHTTP:
		if c.HTTP == nil {
			c.HTTP = &HTTPCheckConfig{}
		}
		applyHTTPDefaults(c.HTTP, vipPrefix)

	case CheckTypeDNS:
		if c.DNS == nil {
			c.DNS = &DNSCheckConfig{}
		}
		applyDNSDefaults(c.DNS, vipPrefix)

	case CheckTypePing:
		if c.Ping == nil {
			c.Ping = &PingCheckConfig{}
		}
		p := c.Ping
		if p.Count == 0 {
			p.Count = 1
		}
		// Destination defaults to the VIP IP for /32 or /128.
		if p.DstIP == "" {
			p.DstIP = vipHostIP(vipPrefix)
		}

	case CheckTypeUDP:
		if c.UDP == nil {
			c.UDP = &UDPCheckConfig{}
		}
		applyUDPDefaults(c.UDP, vipPrefix)

	case CheckTypeListen:
		if c.Listen == nil {
			c.Listen = &ListenCheckConfig{}
		}
		if c.Listen.Host == "" {
			c.Listen.Host = vipHostIP(vipPrefix)
		}

	case CheckTypeSQL:
		if c.SQL == nil {
			c.SQL = &SQLCheckConfig{}
		}
		applySQLDefaults(c.SQL, vipPrefix)

	case CheckTypeKafka:
		if c.Kafka == nil {
			c.Kafka = &KafkaCheckConfig{}
		}
		applyKafkaDefaults(c.Kafka, vipPrefix)

	case CheckTypeMongoDB:
		if c.MongoDB == nil {
			c.MongoDB = &MongoDBCheckConfig{}
		}
		applyMongoDBDefaults(c.MongoDB, vipPrefix)

	case CheckTypeTCP:
		if c.TCP == nil {
			c.TCP = &TCPCheckConfig{}
		}
		if c.TCP.Host == "" {
			c.TCP.Host = vipHostIP(vipPrefix)
		}

	case CheckTypeGRPC:
		if c.GRPC == nil {
			c.GRPC = &GRPCCheckConfig{}
		}
		if c.GRPC.Host == "" {
			c.GRPC.Host = vipHostIP(vipPrefix)
		}
	}
}

func applyHTTPDefaults(h *HTTPCheckConfig, vipPrefix string) {
	if h.URL == "" {
		h.URL = "/"
	}

	// Canonicalise header names so a user-supplied key in any casing is
	// found by the exact-key lookups below (one Host key, never two).
	headers := make(map[string]string, len(h.Headers))
	for k, v := range h.Headers {
		headers[http.CanonicalHeaderKey(k)] = v
	}
	h.Headers = headers

	// Parse full URL to derive proto, port, Host header, and TLS server name.
	// h.Host is intentionally NOT set from the URL hostname so that it falls
	// through to the VIP IP default below — the check must connect to the VIP.
	var urlHostname string // non-empty non-IP hostname parsed from a full URL
	if u, err := url.Parse(h.URL); err == nil && u.Scheme != "" {
		// Full URL like https://example.com/readyz or http://localhost:9428/health
		if h.Proto == "" {
			h.Proto = u.Scheme
		}
		if h.Port == 0 && u.Port() != "" {
			if p, err := net.LookupPort("tcp", u.Port()); err == nil {
				h.Port = uint16(p)
			}
		}
		// Set Host header from URL hostname if not already set.
		if _, ok := h.Headers["Host"]; !ok && u.Hostname() != "" {
			h.Headers["Host"] = u.Host // includes port if non-default
		}
		if hn := u.Hostname(); hn != "" && net.ParseIP(hn) == nil {
			urlHostname = hn
		}
		// Rewrite URL to just the path (+ query).
		path := u.RequestURI()
		if path == "" {
			path = "/"
		}
		h.URL = path
	}

	if h.Proto == "" {
		h.Proto = "http"
	}

	// In proxy mode the origin host the proxy fetches is the URL hostname, not
	// the VIP. The proxy is what resolves and connects to the origin, so the
	// check must target the URL hostname rather than the VIP IP.
	if h.Proxy != "" && h.Host == "" && urlHostname != "" {
		h.Host = urlHostname
	}

	// Host defaults to VIP IP for /32 or /128.
	if h.Host == "" {
		h.Host = vipHostIP(vipPrefix)
	}

	// Default tls_server_name to the URL hostname for HTTPS checks where the
	// connect host (cfg.Host) differs from the URL hostname — covers both the
	// VIP-IP case (host is a bare IP) and the k8s-service case (host is a
	// different DNS name, e.g. nginx-tls.svc.cluster.local vs web.example.test).
	// Skipped in proxy mode: the transport connects to the proxy and the URL
	// hostname is already used for SNI/verification against the origin.
	if h.Proxy == "" && h.TLSServerName == "" && urlHostname != "" && h.Proto == "https" && h.Host != urlHostname {
		h.TLSServerName = urlHostname
	}

	// Port defaults from proto.
	if h.Port == 0 {
		if h.Proto == "https" {
			h.Port = 443
		} else {
			h.Port = 80
		}
	}

	if h.Method == "" {
		h.Method = "GET"
	}
	if len(h.ResponseCodes) == 0 {
		h.ResponseCodes = []int{200}
	}

	// Default User-Agent.
	if _, ok := h.Headers["User-Agent"]; !ok {
		h.Headers["User-Agent"] = "pathosd-check/1.0"
	}

	// When response_jq is set, default Accept to application/json.
	if h.ResponseJQ != "" {
		if _, ok := h.Headers["Accept"]; !ok {
			h.Headers["Accept"] = "application/json"
		}
	}
}

func applyDNSDefaults(d *DNSCheckConfig, vipPrefix string) {
	if d.Port == 0 {
		d.Port = 53
	}
	// Normalise to upper case: the resolver maps the name to a query type
	// with an exact (case-sensitive) lookup.
	d.QueryType = strings.ToUpper(d.QueryType)
	if d.QueryType == "" {
		d.QueryType = "A"
	}
	// Resolver defaults to VIP IP (we're checking our own DNS server).
	if d.Resolver == "" {
		d.Resolver = vipHostIP(vipPrefix)
	}
}

func applyUDPDefaults(u *UDPCheckConfig, vipPrefix string) {
	// Host defaults to VIP IP for /32 or /128.
	if u.Host == "" {
		u.Host = vipHostIP(vipPrefix)
	}
	// Default payload: a single null byte — enough to trigger ICMP port-unreachable
	// when nothing is listening, without being a valid application message.
	if u.Payload == "" {
		u.Payload = "\x00"
	}
}

func applyPolicyDefaults(p *PolicyConfig) {
	if p.FailAction == "" {
		p.FailAction = "lower_priority"
	}

	// Keep lower_priority block always initialized so policy consumers can rely
	// on a stable shape regardless of fail_action.
	if p.LowerPriority == nil {
		p.LowerPriority = &LowerPriorityConfig{}
	}

	if p.LowerPriority.ASPathPrepend == nil {
		p.LowerPriority.ASPathPrepend = new(6)
	}

	// Same for the announce block: always present, prepend defaults to 0.
	if p.Announce == nil {
		p.Announce = &AnnounceConfig{}
	}
	if p.Announce.ASPathPrepend == nil {
		p.Announce.ASPathPrepend = new(0)
	}
}
