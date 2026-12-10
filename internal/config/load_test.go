package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const minimalYAML = `
schema: v1
router:
  asn: 65001
  router_id: 10.0.0.1
api:
  listen: ":8080"
bgp:
  neighbors:
    - name: spine-1
      address: 10.0.0.254
      peer_asn: 65000
vips:
  - name: web-vip
    prefix: 10.10.1.1/32
    check:
      type: http
      http:
        url: /healthz
        method: GET
    policy:
      fail_action: withdraw
`

const minimalTOML = `
schema = "v1"

[router]
asn = 65001
router_id = "10.0.0.1"

[api]
listen = ":8080"

[[bgp.neighbors]]
name = "spine-1"
address = "10.0.0.254"
peer_asn = 65000

[[vips]]
name = "web-vip"
prefix = "10.10.1.1/32"

  [vips.check]
  type = "http"

    [vips.check.http]
    url = "/healthz"
    method = "GET"

  [vips.policy]
  fail_action = "withdraw"
`

func TestParse_YAML(t *testing.T) {
	cfg, err := Parse([]byte(minimalYAML), "yaml")
	require.NoError(t, err)
	require.NotNil(t, cfg)

	assert.Equal(t, "v1", cfg.Schema)
	assert.Equal(t, uint32(65001), cfg.Router.ASN)
	assert.Equal(t, "10.0.0.1", cfg.Router.RouterID)
	require.Len(t, cfg.BGP.Neighbors, 1)
	assert.Equal(t, "spine-1", cfg.BGP.Neighbors[0].Name)
	require.Len(t, cfg.VIPs, 1)
	assert.Equal(t, "web-vip", cfg.VIPs[0].Name)
	assert.Equal(t, "10.10.1.1/32", cfg.VIPs[0].Prefix)
}

func TestParse_TOML(t *testing.T) {
	cfg, err := Parse([]byte(minimalTOML), "toml")
	require.NoError(t, err)
	require.NotNil(t, cfg)

	assert.Equal(t, "v1", cfg.Schema)
	assert.Equal(t, uint32(65001), cfg.Router.ASN)
	assert.Equal(t, "10.0.0.1", cfg.Router.RouterID)
	require.Len(t, cfg.BGP.Neighbors, 1)
	assert.Equal(t, "spine-1", cfg.BGP.Neighbors[0].Name)
	require.Len(t, cfg.VIPs, 1)
	assert.Equal(t, "web-vip", cfg.VIPs[0].Name)
}

const minimalJSON = `{"schema":"v1","router":{"asn":65001,"router_id":"10.0.0.1"},"api":{"listen":":8080"},"bgp":{"neighbors":[{"name":"spine-1","address":"10.0.0.254","peer_asn":65000}]},"vips":[{"name":"web-vip","prefix":"10.10.1.1/32","check":{"type":"http","http":{"url":"/healthz","method":"GET"}},"policy":{"fail_action":"withdraw"}}]}`

func TestParse_JSON(t *testing.T) {
	cfg, err := Parse([]byte(minimalJSON), "yaml")
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "v1", cfg.Schema)
	assert.Equal(t, uint32(65001), cfg.Router.ASN)
	require.Len(t, cfg.VIPs, 1)
	assert.Equal(t, "web-vip", cfg.VIPs[0].Name)
}

func TestParse_UnsupportedFormat(t *testing.T) {
	_, err := Parse([]byte("{}"), "xml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported config format")
}

func TestParse_EmptyFormat(t *testing.T) {
	_, err := Parse([]byte(""), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported config format")
}

func TestParse_InvalidYAML(t *testing.T) {
	_, err := Parse([]byte("{\ninvalid yaml ["), "yaml")
	require.Error(t, err)
}

func TestParse_InvalidTOML(t *testing.T) {
	_, err := Parse([]byte("[[invalid toml"), "toml")
	require.Error(t, err)
}

func TestDetectFormat(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"config.yaml", "yaml"},
		{"config.yml", "yaml"},
		{"config.YAML", "yaml"},
		{"config.YML", "yaml"},
		{"config.toml", "toml"},
		{"config.TOML", "toml"},
		{"/etc/pathosd/pathosd.yaml", "yaml"},
		{"/etc/pathosd/pathosd.toml", "toml"},
		{"config.json", "yaml"},
		{"config.JSON", "yaml"},
		{"config", ""},
		{"config.ini", ".ini"},
	}

	for _, tc := range tests {
		// t.Run(tc.path, func(t *testing.T) {
		assert.Equal(t, tc.want, detectFormat(tc.path), "path: %s", tc.path)
		// })
	}
}

func TestLoad_ExampleYAML(t *testing.T) {
	t.Setenv("DB_PASSWORD", "example") // examples reference %{DB_PASSWORD}
	t.Setenv("KAFKA_PASSWORD", "example")
	t.Setenv("MONGODB_PASSWORD", "example")
	cfg, err := Load("../../examples/pathosd.yaml")
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "v1", cfg.Schema)
	assert.NotEmpty(t, cfg.BGP.Neighbors)
	assert.NotEmpty(t, cfg.VIPs)
}

func TestLoad_ExampleTOML(t *testing.T) {
	t.Setenv("DB_PASSWORD", "example") // examples reference %{DB_PASSWORD}
	t.Setenv("KAFKA_PASSWORD", "example")
	t.Setenv("MONGODB_PASSWORD", "example")
	cfg, err := Load("../../examples/pathosd.toml")
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "v1", cfg.Schema)
	assert.NotEmpty(t, cfg.BGP.Neighbors)
	assert.NotEmpty(t, cfg.VIPs)
}

func TestLoad_ParseErrorDoesNotQuoteExpandedSecrets(t *testing.T) {
	t.Setenv("PATHOSD_TEST_SECRET", "SuperSecret123")
	write := func(name, body string) string {
		p := filepath.Join(t.TempDir(), name)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
		return p
	}

	for name, body := range map[string]string{
		"syntax error next to the secret": "schema: v1\nrouter:\n  router_id: \"%{PATHOSD_TEST_SECRET}\"\n  asn: [1,\n",
		"type error on the secret":        "schema: v1\nrouter:\n  asn: \"%{PATHOSD_TEST_SECRET}\"\n",
		"type error near the secret":      "schema: v1\nrouter:\n  asn: notanumber\n  router_id: \"%{PATHOSD_TEST_SECRET}\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(write("c.yaml", body))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "SuperSecret123")
			assert.NotContains(t, err.Error(), "router_id", "no source lines at all")
			assert.Regexp(t, `YAML parse error: \[\d+:\d+\] `, err.Error(), "position and message are kept")
		})
	}

	t.Run("toml", func(t *testing.T) {
		_, err := Load(write("c.toml", "schema = \"v1\"\n[router]\nrouter_id = \"%{PATHOSD_TEST_SECRET}\"\nasn = [1,\n"))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "SuperSecret123")
	})

	t.Run("without placeholders the excerpt is kept", func(t *testing.T) {
		_, err := Load(write("c.yaml", "schema: v1\nrouter:\n  asn: notanumber\n"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), ">  3 |   asn: notanumber")
	})
}

func TestLoad_NonexistentFile(t *testing.T) {
	_, err := Load("/nonexistent/path/config.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading config")
}

func TestLoad_AppliesDefaults(t *testing.T) {
	t.Setenv("DB_PASSWORD", "example") // examples reference %{DB_PASSWORD}
	t.Setenv("KAFKA_PASSWORD", "example")
	t.Setenv("MONGODB_PASSWORD", "example")
	// Parse without defaults to confirm they're absent, then Load which applies them.
	raw, err := Parse([]byte(minimalYAML), "yaml")
	require.NoError(t, err)
	assert.Nil(t, raw.BGP.GracefulRestart, "GracefulRestart should be nil before ApplyDefaults")

	// Load applies defaults.
	cfg, err := Load("../../examples/pathosd.yaml")
	require.NoError(t, err)
	assert.NotNil(t, cfg.BGP.GracefulRestart, "GracefulRestart should be set after Load")
}

func TestExpandEnvPlaceholders(t *testing.T) {
	t.Setenv("TEST_IP", "10.0.0.10")
	got, err := expandEnvPlaceholders([]byte("address: %{TEST_IP}\n"))
	require.NoError(t, err)
	assert.Equal(t, "address: 10.0.0.10\n", string(got))
}

func TestExpandEnvPlaceholders_MissingVariable(t *testing.T) {
	got, err := expandEnvPlaceholders([]byte("address: %{MISSING_IP}\n"))
	require.Error(t, err)
	assert.Nil(t, got)
	assert.Contains(t, err.Error(), "MISSING_IP")
}

func TestExpandEnvPlaceholders_EscapedPlaceholder(t *testing.T) {
	t.Setenv("TEST_IP", "10.0.0.10")
	got, err := expandEnvPlaceholders([]byte("literal: %%{TEST_IP}\nactual: %{TEST_IP}\n"))
	require.NoError(t, err)
	assert.Equal(t, "literal: %{TEST_IP}\nactual: 10.0.0.10\n", string(got))
}

func TestLoad_EnvPlaceholdersYAML(t *testing.T) {
	t.Setenv("PATHOSD_TEST_ROUTER_ID", "10.0.0.44")
	t.Setenv("PATHOSD_TEST_NEIGHBOR_IP", "10.0.0.254")

	content := `
schema: v1
router:
  asn: 65001
  router_id: "%{PATHOSD_TEST_ROUTER_ID}"
api:
  listen: ":8080"
bgp:
  neighbors:
    - name: spine-1
      address: "%{PATHOSD_TEST_NEIGHBOR_IP}"
      peer_asn: 65000
vips:
  - name: web-vip
    prefix: 10.10.1.1/32
    check:
      type: http
      http:
        url: /healthz
    policy:
      fail_action: withdraw
`

	cfgPath := filepath.Join(t.TempDir(), "pathosd.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(content), 0o644))

	cfg, err := Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.44", cfg.Router.RouterID)
	assert.Equal(t, "10.0.0.254", cfg.BGP.Neighbors[0].Address)
}

func TestLoad_EnvPlaceholdersMissingVariable(t *testing.T) {
	content := `
schema: v1
router:
  asn: 65001
  router_id: "%{PATHOSD_TEST_ROUTER_ID_MISSING}"
api:
  listen: ":8080"
bgp:
  neighbors:
    - name: spine-1
      address: 10.0.0.254
      peer_asn: 65000
vips:
  - name: web-vip
    prefix: 10.10.1.1/32
    check:
      type: http
      http:
        url: /healthz
    policy:
      fail_action: withdraw
`

	cfgPath := filepath.Join(t.TempDir(), "pathosd.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(content), 0o644))

	_, err := Load(cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expanding environment placeholders")
	assert.Contains(t, err.Error(), "PATHOSD_TEST_ROUTER_ID_MISSING")
}

const multiCheckYAML = `
schema: v1
router:
  asn: 65001
  router_id: 10.0.0.1
api:
  listen: ":8080"
bgp:
  neighbors:
    - name: spine-1
      address: 10.0.0.254
      peer_asn: 65000
vips:
  - name: web-vip
    prefix: 10.10.1.1/32
    checks_policy: "web || (dns && tcp)"
    checks:
      - name: web
        type: http
        interval: 5s
        timeout: 2s
        http:
          url: /healthz
      - type: dns
        dns:
          names: ["example.test."]
      - type: tcp
        tcp:
          port: 80
    policy:
      fail_action: withdraw
`

func TestParse_MultiCheckYAML(t *testing.T) {
	cfg, err := Parse([]byte(multiCheckYAML), "yaml")
	require.NoError(t, err)
	ApplyDefaults(cfg)
	require.Empty(t, Validate(cfg))

	v := cfg.VIPs[0]
	require.Len(t, v.Checks, 3)
	assert.Empty(t, v.Check.Type, "single check stays unset")
	assert.Equal(t, "web || (dns && tcp)", v.ChecksPolicy)
	names := make([]string, 0, 3)
	for _, c := range v.CheckList() {
		names = append(names, c.EffectiveName())
	}
	assert.Equal(t, []string{"web", "dns", "tcp"}, names)
	// Per-check defaults: explicit interval kept, others defaulted.
	assert.Equal(t, 5*time.Second, v.Checks[0].Interval.Duration)
	assert.Equal(t, time.Second, v.Checks[1].Interval.Duration)
	assert.Equal(t, "10.10.1.1", v.Checks[1].DNS.Resolver)
	assert.Equal(t, "10.10.1.1", v.Checks[2].TCP.Host)
	assert.Equal(t, "A", v.Checks[1].DNS.QueryType)
}

func TestParse_SingleCheckDefaultsPolicy(t *testing.T) {
	cfg, err := Parse([]byte(minimalYAML), "yaml")
	require.NoError(t, err)
	ApplyDefaults(cfg)
	assert.Equal(t, ChecksPolicyAll, cfg.VIPs[0].ChecksPolicy)
	assert.Equal(t, ChecksPolicyAll, cfg.VIPs[0].EffectiveChecksPolicy())
	require.Len(t, cfg.VIPs[0].CheckList(), 1)
	assert.Equal(t, "http", cfg.VIPs[0].CheckList()[0].EffectiveName())
}

func TestParse_UnknownKeysAreRejected(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"top level":       {"api:\n", "apii: {}\napi:\n", `unknown field "apii"`},
		"nested struct":   {"  router_id: 10.0.0.1\n", "  router_id: 10.0.0.1\n  router_idd: 10.0.0.2\n", `unknown field "router_idd"`},
		"vip policy typo": {"      fail_action: withdraw\n", "      fail_actoin: withdraw\n", `unknown field "fail_actoin"`},
		"check sub-block": {"        method: GET\n", "        method: GET\n        tls_insecur: true\n", `unknown field "tls_insecur"`},
		"neighbor":        {"      peer_asn: 65000\n", "      peer_asn: 65000\n      auth_pasword: x\n", `unknown field "auth_pasword"`},
	} {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, minimalYAML, tc.old)
			_, err := Parse([]byte(strings.Replace(minimalYAML, tc.old, tc.new, 1)), "yaml")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}

	_, err := Parse([]byte(minimalYAML), "yaml")
	require.NoError(t, err)
}

func TestParse_HiddenKeysHoldAnchors(t *testing.T) {
	const doc = `
schema: v1
.check: &check
  type: http
  interval: 2s
  timeout: 1s
  http:
    url: /healthz
.policy: &policy {fail_action: withdraw}
.notes: {anything: [goes, here]}
router:
  asn: 65001
  router_id: 10.0.0.1
  .comment: hidden keys work at any level
api:
  listen: ":8080"
bgp:
  neighbors:
    - name: spine-1
      address: 10.0.0.254
      peer_asn: 65000
vips:
  - name: web
    prefix: 10.10.1.1/32
    check: *check
    policy: *policy
  - name: api
    prefix: 10.10.1.2/32
    check:
      <<: *check
      rise: 3
    policy: *policy
`
	cfg, err := Parse([]byte(doc), "yaml")
	require.NoError(t, err)
	require.Len(t, cfg.VIPs, 2)
	assert.Equal(t, "/healthz", cfg.VIPs[0].Check.HTTP.URL)
	assert.Equal(t, 2*time.Second, cfg.VIPs[1].Check.Interval.Duration, "merged from the anchor")
	assert.Equal(t, 3, *cfg.VIPs[1].Check.Rise)
	assert.Equal(t, "withdraw", cfg.VIPs[1].Policy.FailAction)

	ApplyDefaults(cfg)
	assert.Empty(t, Validate(cfg))

	// A typo inside a hidden block still surfaces where the block is used.
	_, err = Parse([]byte(strings.Replace(doc, "  interval: 2s\n", "  intervall: 2s\n", 1)), "yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown field "intervall"`)
}

func TestParse_TOMLUnknownKeysAreRejected(t *testing.T) {
	const doc = `
schema = "v1"
[router]
asn = 65001
router_id = "10.0.0.1"
router_idd = "10.0.0.2"
[api]
listen = ":8080"
[bogus]
x = 1
`
	_, err := Parse([]byte(doc), "toml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown key(s): router.router_idd, bogus, bogus.x")

	_, err = Parse([]byte(strings.Replace(strings.Replace(doc, "router_idd = \"10.0.0.2\"\n", "", 1), "[bogus]\nx = 1\n", "", 1)), "toml")
	require.NoError(t, err)
}
