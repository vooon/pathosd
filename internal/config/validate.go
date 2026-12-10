package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// maxTCPMD5KeyLen is the Linux TCP_MD5SIG_MAXKEYLEN.
const maxTCPMD5KeyLen = 80

// Validate checks the config for structural and semantic correctness.
// Returns a slice of errors — empty means valid.
func Validate(cfg *Config) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}

	// Schema version
	if cfg.Schema == "" {
		add("schema", "required")
	} else if cfg.Schema != "v1" {
		add("schema", fmt.Sprintf("unsupported version %q (expected \"v1\")", cfg.Schema))
	}

	// Router
	if cfg.Router.ASN == 0 {
		add("router.asn", "required and must be > 0")
	}
	if cfg.Router.RouterID == "" {
		add("router.router_id", "required")
	} else if ip := net.ParseIP(cfg.Router.RouterID); ip == nil || ip.To4() == nil {
		add("router.router_id", fmt.Sprintf("must be a valid IPv4 address, got %q", cfg.Router.RouterID))
	}
	if cfg.Router.LocalAddress != "" {
		if ip := net.ParseIP(cfg.Router.LocalAddress); ip == nil {
			add("router.local_address", fmt.Sprintf("must be a valid IP address, got %q", cfg.Router.LocalAddress))
		}
	}

	if cfg.Router.LocalAddressIPv6 != "" {
		if ip := net.ParseIP(cfg.Router.LocalAddressIPv6); ip == nil || ip.To4() != nil {
			add("router.local_address_ipv6", fmt.Sprintf("must be a valid IPv6 address, got %q", cfg.Router.LocalAddressIPv6))
		}
	}

	// IPv6 VIPs are originated with the local_address_ipv6 as the IPv6 next-hop
	// (the router-id is always IPv4), so local_address_ipv6 is required when any
	// VIP is IPv6.
	if hasIPv6VIP(cfg) && cfg.Router.LocalAddressIPv6 == "" {
		add("router.local_address_ipv6", "required as an IPv6 address when any VIP prefix is IPv6 (used as the IPv6 next-hop)")
	}

	// API
	if cfg.API.Listen == "" {
		add("api.listen", "required")
	}
	for _, tmo := range []struct {
		path string
		d    *Duration
	}{
		{"api.read_header_timeout", cfg.API.ReadHeaderTimeout},
		{"api.read_timeout", cfg.API.ReadTimeout},
		{"api.write_timeout", cfg.API.WriteTimeout},
		{"api.idle_timeout", cfg.API.IdleTimeout},
	} {
		if tmo.d != nil && tmo.d.Duration < 0 {
			add(tmo.path, fmt.Sprintf("must be >= 0 (0 disables), got %s", tmo.d.Duration))
		}
	}

	// Logging
	switch cfg.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		add("logging.level", fmt.Sprintf("must be one of debug, info, warn, error; got %q", cfg.Logging.Level))
	}
	switch cfg.Logging.Format {
	case "text", "json":
	default:
		add("logging.format", fmt.Sprintf("must be one of text, json; got %q", cfg.Logging.Format))
	}
	switch cfg.Logging.OTelLevel {
	case "", "debug", "info", "warn", "error":
	default:
		add("logging.otel_level", fmt.Sprintf("must be one of debug, info, warn, error; got %q", cfg.Logging.OTelLevel))
	}

	// BGP neighbors
	if cfg.BGP.ListenAddress != "" {
		if ip := net.ParseIP(cfg.BGP.ListenAddress); ip == nil {
			add("bgp.listen_address", fmt.Sprintf("must be a valid IP address, got %q", cfg.BGP.ListenAddress))
		}
	}
	if cfg.BGP.ListenPort != 0 && cfg.BGP.ListenPort != -1 && (cfg.BGP.ListenPort < 1 || cfg.BGP.ListenPort > 65535) {
		add("bgp.listen_port", fmt.Sprintf("must be -1 (disabled) or in range 1..65535, got %d", cfg.BGP.ListenPort))
	}
	if cfg.BGP.GoBGPAPI.Enabled {
		if cfg.BGP.GoBGPAPI.Listen == "" {
			add("bgp.gobgp_api.listen", "required when bgp.gobgp_api.enabled is true")
		} else if err := validateGoBGPAPIListen(cfg.BGP.GoBGPAPI.Listen); err != nil {
			add("bgp.gobgp_api.listen", err.Error())
		}
	} else if cfg.BGP.GoBGPAPI.Listen != "" {
		add("bgp.gobgp_api.listen", "set bgp.gobgp_api.enabled=true to use this field")
	}

	if len(cfg.BGP.Neighbors) == 0 {
		add("bgp.neighbors", "at least one neighbor is required")
	}

	neighborNames := make(map[string]bool)
	for i, n := range cfg.BGP.Neighbors {
		prefix := fmt.Sprintf("bgp.neighbors[%d]", i)

		if n.Name == "" {
			add(prefix+".name", "required")
		} else if neighborNames[n.Name] {
			add(prefix+".name", fmt.Sprintf("duplicate neighbor name %q", n.Name))
		} else {
			neighborNames[n.Name] = true
		}

		if n.Address == "" {
			add(prefix+".address", "required")
		} else if ip := net.ParseIP(n.Address); ip == nil {
			add(prefix+".address", fmt.Sprintf("must be a valid IP address, got %q", n.Address))
		}
		if n.LocalAddress != "" {
			if ip := net.ParseIP(n.LocalAddress); ip == nil {
				add(prefix+".local_address", fmt.Sprintf("must be a valid IP address, got %q", n.LocalAddress))
			}
		}

		if n.PeerASN == 0 {
			add(prefix+".peer_asn", "required and must be > 0")
		}

		if len(n.AuthPassword) > maxTCPMD5KeyLen {
			add(prefix+".auth_password", fmt.Sprintf("must be at most %d bytes (TCP MD5 key limit), got %d", maxTCPMD5KeyLen, len(n.AuthPassword)))
		}

		if !n.EnableMultihop && n.MultihopTTL != 0 {
			add(prefix+".multihop_ttl", "has no effect when enable_multihop is false")
		}
		if n.EnableMultihop && n.MultihopTTL != 0 && n.MultihopTTL < 2 {
			add(prefix+".multihop_ttl", fmt.Sprintf("must be 0 (default 255) or >= 2, got %d", n.MultihopTTL))
		}

		if n.BFD != nil && n.BFD.Enabled {
			if n.EnableMultihop {
				add(prefix+".bfd", "BFD is not supported with eBGP multihop (RFC 5883 multihop BFD is not implemented)")
			}
			if n.BFD.Port != 0 && (n.BFD.Port < 1 || n.BFD.Port > 65535) {
				add(prefix+".bfd.port", fmt.Sprintf("must be in range 1..65535, got %d", n.BFD.Port))
			}
			if n.BFD.DetectionMultiplier == 1 {
				add(prefix+".bfd.detection_multiplier", "must be >= 2 when set (RFC 5880 §6.8.4)")
			}
		}
	}

	// VIPs
	if len(cfg.VIPs) == 0 {
		add("vips", "at least one VIP is required")
	}

	vipNames := make(map[string]bool)
	vipPrefixes := make(map[string]bool)
	for i, v := range cfg.VIPs {
		prefix := fmt.Sprintf("vips[%d]", i)
		errs = append(errs, validateVIP(prefix, &v, vipNames, vipPrefixes)...)
	}

	errs = append(errs, validateOTel(&cfg.OTel)...)

	return errs
}

func validateOTel(o *OTelConfig) []error {
	if o.Endpoint == "" {
		return nil
	}
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}
	if _, _, err := ParseOTelEndpoint(o.Endpoint); err != nil {
		add(".otel.endpoint", err.Error())
	}
	for _, sig := range []struct {
		path string
		ep   string
	}{
		{".otel.traces.endpoint", o.Traces.Endpoint},
		{".otel.metrics.endpoint", o.Metrics.Endpoint},
		{".otel.logs.endpoint", o.Logs.Endpoint},
	} {
		if sig.ep != "" {
			if _, _, err := ParseOTelEndpoint(sig.ep); err != nil {
				add(sig.path, err.Error())
			}
		}
	}
	if o.ServiceName == "" {
		add(".otel.service_name", "must not be empty")
	}
	return errs
}

func validateVIP(prefix string, v *VIPConfig, names, prefixes map[string]bool) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}

	if v.Name == "" {
		add(prefix+".name", "required")
	} else if names[v.Name] {
		add(prefix+".name", fmt.Sprintf("duplicate VIP name %q", v.Name))
	} else {
		names[v.Name] = true
	}

	if v.Prefix == "" {
		add(prefix+".prefix", "required")
	} else {
		_, ipNet, err := net.ParseCIDR(v.Prefix)
		if err != nil {
			add(prefix+".prefix", fmt.Sprintf("must be a valid CIDR, got %q", v.Prefix))
		} else {
			canonical := ipNet.String()
			if prefixes[canonical] {
				add(prefix+".prefix", fmt.Sprintf("duplicate VIP prefix %q", v.Prefix))
			} else {
				prefixes[canonical] = true
			}
		}
	}

	if v.LocalInterface != "" && !v.RequireLocalAddress {
		add(prefix+".local_interface", "requires require_local_address: true")
	}

	// Exactly one of check / checks.
	single := v.Check.Type != "" || v.Check.HTTP != nil || v.Check.DNS != nil || v.Check.Ping != nil ||
		v.Check.TCP != nil || v.Check.UDP != nil || v.Check.GRPC != nil || v.Check.Listen != nil || v.Check.SQL != nil || v.Check.Kafka != nil || v.Check.MongoDB != nil
	switch {
	case single && len(v.Checks) > 0:
		add(prefix+".checks", "cannot be combined with check; move the single check into the list")
	case !single && len(v.Checks) == 0:
		add(prefix+".check", "required (or use checks for several)")
	}

	checkPath := func(i int) string {
		if len(v.Checks) > 0 {
			return fmt.Sprintf("%s.checks[%d]", prefix, i)
		}
		return prefix + ".check"
	}
	checkNames := make(map[string]int)
	for i, c := range v.CheckList() {
		path := checkPath(i)
		if !single && len(v.Checks) == 0 {
			break
		}
		name := c.EffectiveName()
		if c.Name != "" {
			if err := ValidateCheckName(c.Name); err != nil {
				add(path+".name", err.Error())
			}
		}
		if j, dup := checkNames[name]; dup {
			if c.Name == "" {
				add(path+".name", fmt.Sprintf("required: another %s check (%s) has no name either", c.Type, checkPath(j)))
			} else {
				add(path+".name", fmt.Sprintf("duplicate check name %q (also %s)", name, checkPath(j)))
			}
		} else {
			checkNames[name] = i
		}

		// Check interval / timeout: both positive (a ticker panics on a
		// non-positive interval, and a non-positive timeout fails every
		// probe), timeout below interval.
		if c.Interval != nil && c.Interval.Duration <= 0 {
			add(path+".interval", fmt.Sprintf("must be positive, got %s", c.Interval.Duration))
		}
		if c.Timeout != nil && c.Timeout.Duration <= 0 {
			add(path+".timeout", fmt.Sprintf("must be positive, got %s", c.Timeout.Duration))
		}
		if c.Interval != nil && c.Timeout != nil && c.Interval.Duration > 0 && c.Timeout.Duration > 0 {
			if c.Timeout.Duration >= c.Interval.Duration {
				add(path+".timeout", fmt.Sprintf(
					"must be less than interval (%s), got %s",
					c.Interval.Duration, c.Timeout.Duration))
			}
		}

		// Rise / fall
		if c.Rise != nil && *c.Rise < 1 {
			add(path+".rise", "must be >= 1")
		}
		if c.Fall != nil && *c.Fall < 1 {
			add(path+".fall", "must be >= 1")
		}

		// Check config
		errs = append(errs, validateCheck(path, c, v.Prefix)...)
	}

	if v.ChecksPolicy != "" && v.ChecksPolicy != ChecksPolicyAll && v.ChecksPolicy != ChecksPolicyAny {
		if len(v.Checks) == 0 {
			add(prefix+".checks_policy", "an expression needs checks (several checks); with a single check it must be omitted")
		} else if len(checkNames) == len(v.Checks) {
			names := make([]string, 0, len(checkNames))
			for n := range checkNames {
				names = append(names, n)
			}
			if _, err := CompileChecksPolicy(v.ChecksPolicy, names); err != nil {
				add(prefix+".checks_policy", err.Error())
			}
		}
	}

	// Policy config
	errs = append(errs, validatePolicy(prefix+".policy", &v.Policy)...)

	return errs
}

func validateCheck(prefix string, c *CheckConfig, vipPrefix string) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}

	switch c.Type {
	case CheckTypeHTTP:
		if c.HTTP == nil {
			add(prefix+".http", "required when type is \"http\"")
		} else {
			errs = append(errs, validateHTTPCheck(prefix+".http", c.HTTP, vipPrefix)...)
		}

	case CheckTypeDNS:
		if c.DNS == nil {
			add(prefix+".dns", "required when type is \"dns\"")
		} else {
			d := c.DNS
			if len(d.Names) == 0 {
				add(prefix+".dns.names", "at least one DNS name is required")
			}
			validQTypes := map[string]bool{
				"A": true, "AAAA": true, "CNAME": true, "PTR": true,
				"NS": true, "MX": true, "SOA": true, "TXT": true, "SRV": true,
			}
			if !validQTypes[strings.ToUpper(d.QueryType)] {
				add(prefix+".dns.query_type", fmt.Sprintf("unsupported query type %q", d.QueryType))
			}
		}

	case CheckTypePing:
		if c.Ping == nil {
			add(prefix+".ping", "required when type is \"ping\"")
		} else {
			p := c.Ping
			if p.DstIP == "" {
				if !isSingleHost(vipPrefix) {
					add(prefix+".ping.dst_ip", "required when vip prefix is not a /32 or /128")
				}
			} else if net.ParseIP(p.DstIP) == nil {
				add(prefix+".ping.dst_ip", fmt.Sprintf("must be a valid IP address, got %q", p.DstIP))
			}
			if p.SrcIP != "" && net.ParseIP(p.SrcIP) == nil {
				add(prefix+".ping.src_ip", fmt.Sprintf("must be a valid IP address, got %q", p.SrcIP))
			}
			if p.Count < 1 || p.Count > 60 {
				add(prefix+".ping.count", fmt.Sprintf("must be 1..60, got %d", p.Count))
			}
			if p.Timeout != nil && p.Timeout.Duration <= 0 {
				add(prefix+".ping.timeout", fmt.Sprintf("must be positive, got %s", p.Timeout.Duration))
			}
			if p.Interval != nil && p.Interval.Duration <= 0 {
				add(prefix+".ping.interval", fmt.Sprintf("must be positive, got %s", p.Interval.Duration))
			}
			if p.MaxLossRatio < 0 || p.MaxLossRatio >= 1.0 {
				add(prefix+".ping.max_loss_ratio", fmt.Sprintf("must be 0 <= x < 1.0, got %f", p.MaxLossRatio))
			}
		}

	case CheckTypeUDP:
		if c.UDP == nil {
			add(prefix+".udp", "required when type is \"udp\"")
		} else {
			u := c.UDP
			if u.Port == 0 {
				add(prefix+".udp.port", "required")
			}
			if u.Host == "" && !isSingleHost(vipPrefix) {
				add(prefix+".udp.host", "required when vip prefix is not a /32 or /128")
			}
		}

	case CheckTypeListen:
		if c.Listen == nil {
			add(prefix+".listen", "required when type is \"listen\"")
		} else {
			l := c.Listen
			if l.Proto != "tcp" && l.Proto != "udp" {
				add(prefix+".listen.proto", fmt.Sprintf("must be tcp or udp, got %q", l.Proto))
			}
			if l.Port == 0 {
				add(prefix+".listen.port", "required")
			}
			if l.Host == "" && !isSingleHost(vipPrefix) {
				add(prefix+".listen.host", "required when vip prefix is not a /32 or /128")
			}
			if l.Host != "" {
				if _, err := netip.ParseAddr(l.Host); err != nil {
					add(prefix+".listen.host", "must be an IP address (no DNS names)")
				}
			}
			if l.NetnsPID < 0 {
				add(prefix+".listen.netns_pid", "must be >= 0")
			}
		}

	case CheckTypeTCP:
		if c.TCP == nil {
			add(prefix+".tcp", "required when type is \"tcp\"")
		} else {
			t := c.TCP
			if t.Port == 0 {
				add(prefix+".tcp.port", "required")
			}
			if t.Host == "" && !isSingleHost(vipPrefix) {
				add(prefix+".tcp.host", "required when vip prefix is not a /32 or /128")
			}
		}

	case CheckTypeSQL:
		if c.SQL == nil {
			add(prefix+".sql", "required when type is \"sql\"")
		} else {
			errs = append(errs, validateSQLCheck(prefix+".sql", c.SQL, vipPrefix)...)
		}

	case CheckTypeKafka:
		if c.Kafka == nil {
			add(prefix+".kafka", "required when type is \"kafka\"")
		} else {
			errs = append(errs, validateKafkaCheck(prefix+".kafka", c.Kafka, vipPrefix)...)
		}

	case CheckTypeMongoDB:
		if c.MongoDB == nil {
			add(prefix+".mongodb", "required when type is \"mongodb\"")
		} else {
			errs = append(errs, validateMongoDBCheck(prefix+".mongodb", c.MongoDB, vipPrefix)...)
		}

	case CheckTypeGRPC:
		if c.GRPC == nil {
			add(prefix+".grpc", "required when type is \"grpc\"")
		} else {
			errs = append(errs, validateGRPCCheck(prefix+".grpc", c.GRPC, vipPrefix)...)
		}

	case "":
		add(prefix+".type", "required")
	default:
		add(prefix+".type", fmt.Sprintf("unsupported check type %q", c.Type))
	}

	return errs
}

func validateMongoDBCheck(prefix string, m *MongoDBCheckConfig, vipPrefix string) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}
	if m.Host == "" && !isSingleHost(vipPrefix) {
		add(prefix+".host", "required when VIP prefix is not /32 or /128")
	}
	switch m.NodeState {
	case "", MongoDBNodeStateAny, MongoDBNodeStatePrimary, MongoDBNodeStateSecondary:
	default:
		add(prefix+".node_state", fmt.Sprintf("must be any, primary or secondary, got %q", m.NodeState))
	}
	if m.User == "" {
		if m.Password != "" {
			add(prefix+".password", "requires user")
		}
		if m.AuthSource != "" {
			add(prefix+".auth_source", "requires user")
		}
	} else if m.Password == "" {
		add(prefix+".password", "required when user is set")
	}
	if !m.TLS {
		if m.TLSInsecure {
			add(prefix+".tls_insecure", "requires tls: true")
		}
		if m.TLSCACert != "" {
			add(prefix+".tls_ca_cert", "requires tls: true")
		}
		if m.TLSServerName != "" {
			add(prefix+".tls_server_name", "requires tls: true")
		}
	}
	if m.TLSInsecure && m.TLSCACert != "" {
		add(prefix+".tls_insecure", "mutually exclusive with tls_ca_cert")
	}
	return errs
}

func validateKafkaCheck(prefix string, k *KafkaCheckConfig, vipPrefix string) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}
	if k.Host == "" && !isSingleHost(vipPrefix) {
		add(prefix+".host", "required when VIP prefix is not /32 or /128")
	}
	if k.MinBrokers < 0 {
		add(prefix+".min_brokers", "must be >= 1")
	}
	if !k.TLS {
		if k.TLSInsecure {
			add(prefix+".tls_insecure", "requires tls: true")
		}
		if k.TLSCACert != "" {
			add(prefix+".tls_ca_cert", "requires tls: true")
		}
		if k.TLSServerName != "" {
			add(prefix+".tls_server_name", "requires tls: true")
		}
	}
	if k.TLSInsecure && k.TLSCACert != "" {
		add(prefix+".tls_insecure", "mutually exclusive with tls_ca_cert")
	}
	if s := k.SASL; s != nil {
		switch s.Mechanism {
		case KafkaSASLPlain, KafkaSASLScramSHA256, KafkaSASLScramSHA512:
		case "":
			add(prefix+".sasl.mechanism", "required (plain, scram-sha-256 or scram-sha-512)")
		default:
			add(prefix+".sasl.mechanism", fmt.Sprintf("must be plain, scram-sha-256 or scram-sha-512, got %q", s.Mechanism))
		}
		if s.User == "" {
			add(prefix+".sasl.user", "required")
		}
		if s.Password == "" {
			add(prefix+".sasl.password", "required")
		}
	}
	return errs
}

func validateSQLCheck(prefix string, s *SQLCheckConfig, vipPrefix string) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}
	switch s.Driver {
	case SQLDriverMySQL, SQLDriverPostgres:
	case "":
		add(prefix+".driver", "required (mysql or postgres)")
	default:
		add(prefix+".driver", fmt.Sprintf("must be mysql or postgres, got %q", s.Driver))
	}
	if s.User == "" {
		add(prefix+".user", "required")
	}
	if s.Host == "" && !isSingleHost(vipPrefix) {
		add(prefix+".host", "required when VIP prefix is not /32 or /128")
	}
	if s.MaxRows < 0 {
		add(prefix+".max_rows", "must be >= 1")
	}
	if !s.TLS {
		if s.TLSInsecure {
			add(prefix+".tls_insecure", "requires tls: true")
		}
		if s.TLSCACert != "" {
			add(prefix+".tls_ca_cert", "requires tls: true")
		}
		if s.TLSServerName != "" {
			add(prefix+".tls_server_name", "requires tls: true")
		}
	}
	if s.TLSInsecure && s.TLSCACert != "" {
		add(prefix+".tls_insecure", "mutually exclusive with tls_ca_cert")
	}
	names := make(map[string]int)
	for i, q := range s.Queries {
		qp := fmt.Sprintf("%s.queries[%d]", prefix, i)
		if strings.TrimSpace(q.SQL) == "" {
			add(qp+".sql", "required")
		}
		name := q.EffectiveName(i)
		if j, dup := names[name]; dup {
			add(qp+".name", fmt.Sprintf("duplicate query name %q (also %s.queries[%d])", name, prefix, j))
		} else {
			names[name] = i
		}
		if q.ResultJQ != "" {
			if _, err := CompileJQ(q.ResultJQ); err != nil {
				add(qp+".result_jq", fmt.Sprintf("invalid jq expression: %v", err))
			}
		}
	}
	return errs
}

func validateHTTPCheck(prefix string, h *HTTPCheckConfig, vipPrefix string) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}

	if h.Proto != "" {
		switch h.Proto {
		case "http", "https":
		default:
			add(prefix+".proto", fmt.Sprintf("must be http or https, got %q", h.Proto))
		}
	}

	switch h.Method {
	case "GET":
	case "HEAD":
		// A HEAD response has no body, so a body matcher could never pass.
		if h.ResponseText != "" {
			add(prefix+".response_text", "cannot be used with method HEAD (no response body)")
		}
		if h.ResponseRegex != "" {
			add(prefix+".response_regex", "cannot be used with method HEAD (no response body)")
		}
		if h.ResponseJQ != "" {
			add(prefix+".response_jq", "cannot be used with method HEAD (no response body)")
		}
	default:
		add(prefix+".method", fmt.Sprintf("must be GET or HEAD, got %q", h.Method))
	}

	// Host is required when VIP prefix is not a single address.
	if h.Host == "" && !isSingleHost(vipPrefix) {
		add(prefix+".host", "required when VIP prefix is not /32 or /128")
	}

	if h.ResponseRegex != "" {
		if _, err := regexp.Compile(h.ResponseRegex); err != nil {
			add(prefix+".response_regex", fmt.Sprintf("invalid regex: %v", err))
		}
	}
	if h.ResponseJQ != "" {
		if _, err := CompileJQ(h.ResponseJQ); err != nil {
			add(prefix+".response_jq", fmt.Sprintf("invalid jq expression: %v", err))
		}
	}

	if h.TLSCACert != "" && h.TLSInsecure {
		add(prefix+".tls_ca_cert", "cannot be set together with tls_insecure")
	}

	if h.Proxy != "" {
		u, err := url.Parse(h.Proxy)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			add(prefix+".proxy", fmt.Sprintf("must be a valid http:// or https:// proxy URL, got %q", h.Proxy))
		}
		// Proxy mode requires a resolvable origin hostname (derived from a full
		// url). A path-only url leaves host defaulted to the VIP IP, which a
		// forward proxy cannot meaningfully fetch.
		if h.Host == "" || net.ParseIP(h.Host) != nil {
			add(prefix+".proxy", "requires a full url with a hostname origin (the proxy fetch target)")
		}
	}

	return errs
}

// isSingleHost returns true if the prefix is a /32 (IPv4) or /128 (IPv6).
func isSingleHost(prefix string) bool {
	_, ipNet, err := net.ParseCIDR(prefix)
	if err != nil {
		return false
	}
	ones, bits := ipNet.Mask.Size()
	return (bits == 32 && ones == 32) || (bits == 128 && ones == 128)
}

// hasIPv6VIP reports whether any configured VIP prefix is IPv6.
func hasIPv6VIP(cfg *Config) bool {
	for _, v := range cfg.VIPs {
		if ip, _, err := net.ParseCIDR(v.Prefix); err == nil && ip.To4() == nil {
			return true
		}
	}
	return false
}

func validatePolicy(prefix string, p *PolicyConfig) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}

	switch p.FailAction {
	case "withdraw":
	case "lower_priority":
	case "":
		add(prefix+".fail_action", "required")
	default:
		add(prefix+".fail_action", fmt.Sprintf("must be withdraw or lower_priority, got %q", p.FailAction))
	}

	if p.LowerPriority != nil {
		if p.LowerPriority.ASPathPrepend != nil {
			v := *p.LowerPriority.ASPathPrepend
			if v < 1 || v > 16 {
				add(prefix+".lower_priority.as_path_prepend", fmt.Sprintf("must be 1..16, got %d", v))
			}
		}
		errs = append(errs, validateCommunities(prefix+".lower_priority.communities", p.LowerPriority.Communities)...)
	}

	if p.Announce != nil {
		if p.Announce.ASPathPrepend != nil {
			v := *p.Announce.ASPathPrepend
			if v < 0 || v > 16 {
				add(prefix+".announce.as_path_prepend", fmt.Sprintf("must be 0..16, got %d", v))
			}
		}
		errs = append(errs, validateCommunities(prefix+".announce.communities", p.Announce.Communities)...)
	}

	return errs
}

// validateCommunities checks that every entry is a standard community in
// "ASN:value" form with both halves in 0..65535.
func validateCommunities(path string, communities []string) []error {
	var errs []error
	for i, c := range communities {
		parts := strings.SplitN(c, ":", 2)
		if len(parts) != 2 {
			errs = append(errs, fmt.Errorf("%s[%d]: must be in ASN:value form, got %q", path, i, c))
			continue
		}
		for _, part := range parts {
			if _, err := strconv.ParseUint(part, 10, 16); err != nil {
				errs = append(errs, fmt.Errorf("%s[%d]: must be in ASN:value form with both parts 0..65535, got %q", path, i, c))
				break
			}
		}
	}
	return errs
}

// validGRPCCodeNames lists the recognised gRPC status code names (case-insensitive).
var validGRPCCodeNames = map[string]bool{
	"ok": true, "canceled": true, "unknown": true, "invalidargument": true,
	"deadlineexceeded": true, "notfound": true, "alreadyexists": true,
	"permissiondenied": true, "resourceexhausted": true, "failedprecondition": true,
	"aborted": true, "outofrange": true, "unimplemented": true, "internal": true,
	"unavailable": true, "dataloss": true, "unauthenticated": true,
}

func validateGRPCCheck(prefix string, g *GRPCCheckConfig, vipPrefix string) []error {
	var errs []error
	add := func(path, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s", path, msg))
	}

	if g.Port == 0 {
		add(prefix+".port", "required")
	}
	if g.Host == "" && !isSingleHost(vipPrefix) {
		add(prefix+".host", "required when vip prefix is not a /32 or /128")
	}
	if !g.TLS {
		if g.TLSInsecure {
			add(prefix+".tls_insecure", "requires tls=true")
		}
		if g.TLSCACert != "" {
			add(prefix+".tls_ca_cert", "requires tls=true")
		}
		if g.TLSServerName != "" {
			add(prefix+".tls_server_name", "requires tls=true")
		}
	} else {
		if g.TLSInsecure && g.TLSCACert != "" {
			add(prefix+".tls_ca_cert", "cannot be set together with tls_insecure")
		}
	}
	for _, name := range g.OKCodes {
		// Strip underscores to normalise SCREAMING_SNAKE_CASE → lowered PascalCase
		normalised := strings.ToLower(strings.ReplaceAll(name, "_", ""))
		if !validGRPCCodeNames[normalised] {
			add(prefix+".ok_codes", fmt.Sprintf("unknown gRPC status code %q", name))
		}
	}

	return errs
}

func validateGoBGPAPIListen(listen string) error {
	if after, ok := strings.CutPrefix(listen, "unix://"); ok {
		socketPath := after
		if socketPath == "" {
			return fmt.Errorf("must include socket path for unix:// listener")
		}
		return nil
	}

	if _, _, err := net.SplitHostPort(listen); err != nil {
		return fmt.Errorf("must be host:port or unix:///path, got %q", listen)
	}
	return nil
}
