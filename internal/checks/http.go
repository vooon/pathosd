package checks

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"github.com/prometheus/common/version"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/itchyny/gojq"
	"github.com/vooon/pathosd/internal/config"
	"github.com/vooon/pathosd/internal/model"
)

// maxBodyBytes caps how much of a response body a check reads or drains.
const maxBodyBytes = 1 << 20

// userAgent is the default User-Agent sent by the HTTP check.
func userAgent() string {
	v := version.Version
	if v == "" {
		v = "dev"
	}
	return "pathosd/" + v
}

type HTTPChecker struct {
	cfg     config.HTTPCheckConfig
	client  *http.Client
	reBody  *regexp.Regexp // compiled ResponseRegex, nil if not set
	jqQuery *gojq.Code     // compiled ResponseJQ, nil if not set
	sniHost string         // non-empty when curl --resolve semantics are active (connect to VIP IP, verify TLS against this hostname)
}

func NewHTTPChecker(cfg *config.HTTPCheckConfig) (*HTTPChecker, error) {
	if cfg.TLSInsecure && cfg.TLSCACert != "" {
		return nil, fmt.Errorf("tls_ca_cert cannot be set together with tls_insecure")
	}

	// Without keep_alive every check opens a fresh TCP (and TLS) connection so
	// the full path, including certificate verification, is exercised each time.
	// With keep_alive the connection is reused; Check drains the body to hand it
	// back to the pool.
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{},
		DisableKeepAlives:   !cfg.KeepAlive,
		MaxIdleConnsPerHost: 1,
		IdleConnTimeout:     90 * time.Second,
	}

	// Forward proxy: route the request through the proxy, which resolves and
	// connects to the origin. Credentials in the proxy URL (user:pass@) are
	// sent as Proxy-Authorization automatically.
	if cfg.Proxy != "" {
		proxyURL, err := url.Parse(cfg.Proxy)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy: %w", err)
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}

	if cfg.TLSInsecure {
		transport.TLSClientConfig.InsecureSkipVerify = true
	}
	if cfg.TLSCACert != "" {
		pemData, err := os.ReadFile(cfg.TLSCACert)
		if err != nil {
			return nil, fmt.Errorf("reading tls_ca_cert: %w", err)
		}

		pool, err := x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("loading system cert pool: %w", err)
		}
		if pool == nil {
			pool = x509.NewCertPool()
		}

		if ok := pool.AppendCertsFromPEM(pemData); !ok {
			return nil, fmt.Errorf("parsing tls_ca_cert %q: no certificates found", cfg.TLSCACert)
		}
		transport.TLSClientConfig.RootCAs = pool
	}

	// curl --resolve semantics: when tls_server_name is set, connect to cfg.Host
	// while presenting tls_server_name as TLS SNI and for certificate verification.
	// This avoids "cannot validate certificate for <IP> because it doesn't contain
	// any IP SANs" when the cert is issued for a hostname.
	var sniHost string
	if cfg.TLSServerName != "" && cfg.Proxy == "" {
		sniHost = cfg.TLSServerName
		connectIP := cfg.Host
		transport.TLSClientConfig.ServerName = sniHost
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				port = fmt.Sprintf("%d", cfg.Port)
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(connectIP, port))
		}
	}

	c := &HTTPChecker{
		cfg:     *cfg,
		sniHost: sniHost,
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}

	if cfg.ResponseRegex != "" {
		re, err := regexp.Compile(cfg.ResponseRegex)
		if err != nil {
			return nil, fmt.Errorf("invalid response_regex: %w", err)
		}
		c.reBody = re
	}

	if cfg.ResponseJQ != "" {
		q, err := config.CompileJQ(cfg.ResponseJQ)
		if err != nil {
			return nil, fmt.Errorf("invalid response_jq: %w", err)
		}
		c.jqQuery = q
	}

	return c, nil
}

func (c *HTTPChecker) Type() string { return "http" }

// Close drops the idle connection a keep_alive check holds.
func (c *HTTPChecker) Close() error {
	c.client.CloseIdleConnections()
	return nil
}

func (c *HTTPChecker) Check(ctx context.Context) Result {
	start := time.Now()
	// Use the hostname for the URL when curl --resolve semantics are active so that
	// Go's TLS stack uses it for SNI and certificate verification.
	urlHost := c.cfg.Host
	if c.sniHost != "" {
		urlHost = c.sniHost
	}
	// Bracket bare IPv6 hosts so the URL is well-formed (http://[::1]:80/).
	host := urlHost
	if ip := net.ParseIP(urlHost); ip != nil && ip.To4() == nil {
		host = "[" + urlHost + "]"
	}
	url := fmt.Sprintf("%s://%s:%d%s", c.cfg.Proto, host, c.cfg.Port, c.cfg.URL)

	req, err := http.NewRequestWithContext(ctx, c.cfg.Method, url, nil)
	if err != nil {
		return Result{Duration: time.Since(start), Err: err, Detail: err.Error()}
	}
	// Identify the probe to the backend; some front-ends reject or log
	// clients without a User-Agent. An explicit header wins.
	req.Header.Set("User-Agent", userAgent())
	for k, v := range c.cfg.Headers {
		// Go's transport ignores a Host entry in req.Header and sends
		// req.Host instead, so route the header there. The config layer
		// seeds Headers["Host"] from a full url, which is how a name-based
		// virtual host is reached while connecting to the VIP (issue #95).
		if strings.EqualFold(k, "Host") {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}

	resp, err := c.client.Do(req)
	dur := time.Since(start)
	if err != nil {
		timedOut := ctx.Err() == context.DeadlineExceeded
		return Result{Duration: dur, Err: err, Detail: err.Error(), TimedOut: timedOut}
	}
	defer func() {
		if c.cfg.KeepAlive {
			// Drain what is left so the transport can reuse the connection.
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))
		}
		_ = resp.Body.Close()
	}()

	details := &model.HTTPDetails{StatusCode: resp.StatusCode}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		details.TLSCertNotAfter = resp.TLS.PeerCertificates[0].NotAfter
	}
	result := c.evaluateResponse(ctx, resp, dur)
	result.Details = details
	return result
}

// evaluateResponse applies the status code and body matchers to a response.
func (c *HTTPChecker) evaluateResponse(ctx context.Context, resp *http.Response, dur time.Duration) Result {
	if !slices.Contains(c.cfg.ResponseCodes, resp.StatusCode) {
		return Result{Duration: dur, Detail: fmt.Sprintf("unexpected status %d (want %v)", resp.StatusCode, c.cfg.ResponseCodes)}
	}

	if c.cfg.ResponseText != "" || c.reBody != nil || c.jqQuery != nil {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		if err != nil {
			return Result{Duration: dur, Err: err, Detail: "error reading body"}
		}

		if c.cfg.ResponseText != "" {
			if !strings.Contains(string(body), c.cfg.ResponseText) {
				return Result{Duration: dur, Detail: fmt.Sprintf("body missing %q", c.cfg.ResponseText)}
			}
		}

		if c.reBody != nil {
			if !c.reBody.Match(body) {
				return Result{Duration: dur, Detail: fmt.Sprintf("body does not match regex %q", c.cfg.ResponseRegex)}
			}
		}

		if c.jqQuery != nil {
			var parsed any
			if err := json.Unmarshal(body, &parsed); err != nil {
				return Result{Duration: dur, Err: err, Detail: fmt.Sprintf("response is not valid JSON: %v", err)}
			}
			// Bound jq evaluation by the check deadline as well.
			iter := c.jqQuery.RunWithContext(ctx, parsed)
			v, ok := iter.Next()
			if !ok {
				return Result{Duration: dur, Detail: "jq expression produced no output"}
			}
			if err, isErr := v.(error); isErr {
				return Result{Duration: dur, Err: err, Detail: fmt.Sprintf("jq error: %v", err)}
			}
			if v != true {
				return Result{Duration: dur, Detail: fmt.Sprintf("jq expression is not true: %v", v)}
			}
		}
	}

	return Result{Success: true, Duration: dur, Detail: fmt.Sprintf("HTTP %d OK", resp.StatusCode)}
}
