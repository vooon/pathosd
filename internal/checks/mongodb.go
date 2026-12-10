package checks

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/vooon/pathosd/internal/config"
	"github.com/vooon/pathosd/internal/model"
)

// mongoMaxNameLen caps strings taken from the server's reply before they
// reach details, logs and /status; a healthy server stays far below it.
const mongoMaxNameLen = 128

// mongoClip cuts s to mongoMaxNameLen bytes without splitting a rune.
func mongoClip(s string) string {
	if len(s) <= mongoMaxNameLen {
		return s
	}
	cut := mongoMaxNameLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// mongoCommandNotFound is the server error code for an unknown command;
// servers older than 4.4.2 answer "hello" with it.
const mongoCommandNotFound = 59

// MongoDBChecker connects directly to one mongod or mongos (no replica set
// discovery), authenticates when credentials are configured and runs
// "hello". The check passes when the node's state matches node_state and,
// if replica_set is configured, the node reports that set name.
type MongoDBChecker struct {
	cfg    config.MongoDBCheckConfig
	tls    *tls.Config
	addr   string
	target string
}

func NewMongoDBChecker(cfg *config.MongoDBCheckConfig) (*MongoDBChecker, error) {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port)))
	c := &MongoDBChecker{cfg: *cfg, addr: addr, target: "mongodb " + addr}
	switch c.cfg.NodeState {
	case "":
		c.cfg.NodeState = config.MongoDBNodeStateAny
	case config.MongoDBNodeStateAny, config.MongoDBNodeStatePrimary, config.MongoDBNodeStateSecondary:
	default:
		return nil, fmt.Errorf("unsupported node_state %q", cfg.NodeState)
	}
	if cfg.TLS {
		tc, err := mongoTLSConfig(cfg)
		if err != nil {
			return nil, err
		}
		c.tls = tc
	}
	return c, nil
}

func mongoTLSConfig(cfg *config.MongoDBCheckConfig) (*tls.Config, error) {
	tc := &tls.Config{InsecureSkipVerify: cfg.TLSInsecure, ServerName: cfg.TLSServerName} //nolint:gosec // operator opt-in, validated as exclusive with tls_ca_cert
	if tc.ServerName == "" {
		tc.ServerName = cfg.Host
	}
	if cfg.TLSCACert != "" {
		pem, err := os.ReadFile(cfg.TLSCACert)
		if err != nil {
			return nil, fmt.Errorf("reading tls_ca_cert: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("parsing tls_ca_cert %q: no certificates found", cfg.TLSCACert)
		}
		tc.RootCAs = pool
	}
	return tc, nil
}

func (c *MongoDBChecker) Type() string { return "mongodb" }

func (c *MongoDBChecker) clientOptions() *options.ClientOptions {
	opts := options.Client().
		SetHosts([]string{c.addr}).
		// Talk to this node only, whatever its state; never follow the
		// replica set to another member.
		SetDirect(true).
		SetAppName("pathosd").
		SetMaxPoolSize(1).
		SetRetryReads(false).
		SetRetryWrites(false)
	if c.cfg.User != "" {
		authSource := c.cfg.AuthSource
		if authSource == "" {
			authSource = "admin"
		}
		opts.SetAuth(options.Credential{Username: c.cfg.User, Password: c.cfg.Password, AuthSource: authSource})
	}
	if c.tls != nil {
		opts.SetTLSConfig(c.tls.Clone())
	}
	return opts
}

// mongoHello is the part of a hello/isMaster reply the check looks at.
type mongoHello struct {
	IsWritablePrimary bool   `bson:"isWritablePrimary"` // hello
	IsMaster          bool   `bson:"ismaster"`          // isMaster
	Secondary         bool   `bson:"secondary"`
	ArbiterOnly       bool   `bson:"arbiterOnly"`
	SetName           string `bson:"setName"`
	Primary           string `bson:"primary"`
	Msg               string `bson:"msg"` // "isdbgrid" on mongos
}

func (h *mongoHello) details() *model.MongoDBDetails {
	d := &model.MongoDBDetails{
		Writable:   h.IsWritablePrimary || h.IsMaster,
		ReplicaSet: mongoClip(h.SetName),
		Primary:    mongoClip(h.Primary),
	}
	switch {
	case d.Writable && h.Msg == "isdbgrid":
		d.State = "mongos"
	case d.Writable && h.SetName == "":
		d.State = "standalone"
	case d.Writable:
		d.State = "primary"
	case h.Secondary:
		d.State = "secondary"
	case h.ArbiterOnly:
		d.State = "arbiter"
	default:
		d.State = "other"
	}
	return d
}

// mongoStateMatches reports whether a node in the given state satisfies
// node_state. Everything that is neither writable nor a secondary (arbiter,
// STARTUP, RECOVERING, ROLLBACK, ...) matches nothing.
func mongoStateMatches(want string, d *model.MongoDBDetails) bool {
	secondary := d.State == "secondary"
	switch want {
	case config.MongoDBNodeStatePrimary:
		return d.Writable
	case config.MongoDBNodeStateSecondary:
		return secondary
	default:
		return d.Writable || secondary
	}
}

func (c *MongoDBChecker) Check(ctx context.Context) Result {
	start := time.Now()
	var details *model.MongoDBDetails
	fail := func(err error, detail string) Result {
		r := Result{Duration: time.Since(start), Err: err, Detail: c.target + ": " + detail, TimedOut: ctx.Err() != nil}
		if details != nil {
			r.Details = details
		}
		return r
	}

	// A fresh client per check so every run exercises connect, TLS and
	// authentication; the driver dials on the first command.
	client, err := mongo.Connect(c.clientOptions())
	if err != nil {
		return fail(err, fmt.Sprintf("client: %v", err))
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = client.Disconnect(dctx)
	}()

	hello, err := mongoRunHello(ctx, client)
	if err != nil {
		return fail(err, fmt.Sprintf("hello: %v", err))
	}
	details = hello.details()

	if !mongoStateMatches(c.cfg.NodeState, details) {
		err := fmt.Errorf("node is %s, want %s", details.State, mongoWant(c.cfg.NodeState))
		return fail(err, err.Error())
	}
	if c.cfg.ReplicaSet != "" && hello.SetName != c.cfg.ReplicaSet {
		err := fmt.Errorf("replica set is %q, want %q", details.ReplicaSet, c.cfg.ReplicaSet)
		return fail(err, err.Error())
	}

	detail := c.target + ": " + details.State
	if details.ReplicaSet != "" {
		detail += " in " + details.ReplicaSet
	}
	return Result{Success: true, Duration: time.Since(start), Detail: detail, Details: details}
}

func mongoWant(nodeState string) string {
	if nodeState == config.MongoDBNodeStateAny {
		return "primary or secondary"
	}
	return nodeState
}

func mongoRunHello(ctx context.Context, client *mongo.Client) (*mongoHello, error) {
	var h mongoHello
	admin := client.Database("admin")
	err := admin.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&h)
	var cmdErr mongo.CommandError
	if errors.As(err, &cmdErr) && cmdErr.Code == mongoCommandNotFound {
		h = mongoHello{}
		err = admin.RunCommand(ctx, bson.D{{Key: "isMaster", Value: 1}}).Decode(&h)
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}
