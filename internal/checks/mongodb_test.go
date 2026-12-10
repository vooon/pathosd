package checks

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xdg-go/scram"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/vooon/pathosd/internal/config"
	"github.com/vooon/pathosd/internal/model"
)

// fakeMongo is a minimal MongoDB wire protocol server: it answers the
// handshake (legacy OP_QUERY isMaster), hello/isMaster over OP_MSG and a
// SCRAM-SHA-256 conversation. Everything else gets {ok: 1}.
type fakeMongo struct {
	// hello holds the state fields merged into every hello/isMaster reply.
	hello bson.D
	// noHello makes the server reject "hello" like a pre-4.4.2 mongod.
	noHello bool
	// user and password enable SCRAM-SHA-256 for that account.
	user, password string
}

const (
	mongoOpReply = 1
	mongoOpQuery = 2004
	mongoOpMsg   = 2013
)

func startFakeMongo(t *testing.T, f fakeMongo, tlsCfg *tls.Config) (string, uint16) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), uint16(addr.Port)
}

func (f fakeMongo) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	var conv *scram.ServerConversation
	for {
		var hdr [16]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		size := binary.LittleEndian.Uint32(hdr[0:4])
		reqID := binary.LittleEndian.Uint32(hdr[4:8])
		opcode := binary.LittleEndian.Uint32(hdr[12:16])
		if size < 16 || size > 1<<20 {
			return
		}
		body := make([]byte, size-16)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}

		var raw []byte
		switch opcode {
		case mongoOpQuery: // flags, cstring collection, skip, return, document
			end := bytes.IndexByte(body[4:], 0)
			if end < 0 {
				return
			}
			raw = body[4+end+1+8:]
		case mongoOpMsg: // flagBits, section kind 0, document
			raw = body[5:]
		default:
			return
		}
		var cmd bson.D
		if err := bson.Unmarshal(raw, &cmd); err != nil || len(cmd) == 0 {
			return
		}

		reply, err := bson.Marshal(f.handle(cmd, &conv))
		if err != nil {
			return
		}
		var out []byte
		if opcode == mongoOpQuery {
			out = make([]byte, 16+20)
			binary.LittleEndian.PutUint32(out[12:], mongoOpReply)
			binary.LittleEndian.PutUint32(out[32:], 1) // numberReturned
		} else {
			out = make([]byte, 16+5)
			binary.LittleEndian.PutUint32(out[12:], mongoOpMsg)
		}
		out = append(out, reply...)
		binary.LittleEndian.PutUint32(out[0:], uint32(len(out)))
		binary.LittleEndian.PutUint32(out[8:], reqID) // responseTo
		if _, err := conn.Write(out); err != nil {
			return
		}
	}
}

func (f fakeMongo) handle(cmd bson.D, conv **scram.ServerConversation) bson.D {
	fail := func(code int32, name string) bson.D {
		return bson.D{{Key: "ok", Value: 0}, {Key: "errmsg", Value: name}, {Key: "code", Value: code}, {Key: "codeName", Value: name}}
	}
	payload := func() string {
		for _, e := range cmd {
			if b, ok := e.Value.(bson.Binary); ok && e.Key == "payload" {
				return string(b.Data)
			}
		}
		return ""
	}
	step := func() bson.D {
		resp, err := (*conv).Step(payload())
		if err != nil {
			return fail(18, "AuthenticationFailed")
		}
		return bson.D{
			{Key: "conversationId", Value: int32(1)},
			{Key: "done", Value: (*conv).Done()},
			{Key: "payload", Value: bson.Binary{Data: []byte(resp)}},
			{Key: "ok", Value: 1},
		}
	}

	switch name := strings.ToLower(cmd[0].Key); name {
	case "hello", "ismaster":
		if name == "hello" && f.noHello {
			return fail(mongoCommandNotFound, "CommandNotFound")
		}
		reply := bson.D{
			{Key: "maxBsonObjectSize", Value: int32(16 << 20)},
			{Key: "maxMessageSizeBytes", Value: int32(48000000)},
			{Key: "maxWriteBatchSize", Value: int32(100000)},
			{Key: "minWireVersion", Value: int32(0)},
			{Key: "maxWireVersion", Value: int32(21)},
			{Key: "helloOk", Value: !f.noHello},
			{Key: "ok", Value: 1},
		}
		if f.user != "" {
			reply = append(reply, bson.E{Key: "saslSupportedMechs", Value: bson.A{"SCRAM-SHA-256"}})
		}
		return append(reply, f.hello...)
	case "saslstart":
		if f.user == "" {
			return fail(18, "AuthenticationFailed")
		}
		client, err := scram.SHA256.NewClient(f.user, f.password, "")
		if err != nil {
			return fail(18, "AuthenticationFailed")
		}
		stored, err := client.GetStoredCredentialsWithError(scram.KeyFactors{Salt: "fake-mongo-salt", Iters: 4096})
		if err != nil {
			return fail(18, "AuthenticationFailed")
		}
		server, err := scram.SHA256.NewServer(func(string) (scram.StoredCredentials, error) { return stored, nil })
		if err != nil {
			return fail(18, "AuthenticationFailed")
		}
		*conv = server.NewConversation()
		return step()
	case "saslcontinue":
		if *conv == nil {
			return fail(18, "AuthenticationFailed")
		}
		return step()
	default:
		return bson.D{{Key: "ok", Value: 1}}
	}
}

var (
	mongoStandalone = bson.D{{Key: "isWritablePrimary", Value: true}, {Key: "ismaster", Value: true}}
	mongoPrimary    = bson.D{
		{Key: "isWritablePrimary", Value: true}, {Key: "ismaster", Value: true}, {Key: "secondary", Value: false},
		{Key: "setName", Value: "rs0"}, {Key: "primary", Value: "db1:27017"}, {Key: "me", Value: "db1:27017"},
	}
	mongoSecondary = bson.D{
		{Key: "isWritablePrimary", Value: false}, {Key: "ismaster", Value: false}, {Key: "secondary", Value: true},
		{Key: "setName", Value: "rs0"}, {Key: "primary", Value: "db1:27017"}, {Key: "me", Value: "db2:27017"},
	}
)

func runMongoCheck(t *testing.T, cfg config.MongoDBCheckConfig) Result {
	t.Helper()
	c, err := NewMongoDBChecker(&cfg)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.Check(ctx)
}

func mongoDetails(t *testing.T, r Result) *model.MongoDBDetails {
	t.Helper()
	d, ok := r.Details.(*model.MongoDBDetails)
	require.True(t, ok, "MongoDBDetails expected, detail: %s", r.Detail)
	return d
}

func TestMongoDBChecker_NodeState(t *testing.T) {
	for _, tc := range []struct {
		name      string
		hello     bson.D
		nodeState string
		want      bool
		state     string
		detail    string
	}{
		{"standalone any", mongoStandalone, "", true, "standalone", ": standalone"},
		{"standalone primary", mongoStandalone, "primary", true, "standalone", ": standalone"},
		{"standalone secondary", mongoStandalone, "secondary", false, "standalone", "node is standalone, want secondary"},
		{"primary any", mongoPrimary, "any", true, "primary", ": primary in rs0"},
		{"primary primary", mongoPrimary, "primary", true, "primary", ": primary in rs0"},
		{"primary secondary", mongoPrimary, "secondary", false, "primary", "node is primary, want secondary"},
		{"secondary any", mongoSecondary, "any", true, "secondary", ": secondary in rs0"},
		{"secondary secondary", mongoSecondary, "secondary", true, "secondary", ": secondary in rs0"},
		{"secondary primary", mongoSecondary, "primary", false, "secondary", "node is secondary, want primary"},
		{"recovering any", bson.D{{Key: "setName", Value: "rs0"}}, "any", false, "other", "node is other, want primary or secondary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, port := startFakeMongo(t, fakeMongo{hello: tc.hello}, nil)
			r := runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, NodeState: tc.nodeState})
			assert.Equal(t, tc.want, r.Success, r.Detail)
			assert.Contains(t, r.Detail, tc.detail)
			assert.True(t, strings.HasPrefix(r.Detail, "mongodb "+host+":"), r.Detail)
			assert.Equal(t, tc.state, mongoDetails(t, r).State)
		})
	}

	c, err := NewMongoDBChecker(&config.MongoDBCheckConfig{Host: "h", Port: 1})
	require.NoError(t, err)
	assert.Equal(t, "mongodb", c.Type())
	_, err = NewMongoDBChecker(&config.MongoDBCheckConfig{Host: "h", Port: 1, NodeState: "arbiter"})
	require.Error(t, err)
}

func TestMongoHelloDetails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hello mongoHello
		want  model.MongoDBDetails
		any   bool
	}{
		{"mongos", mongoHello{IsWritablePrimary: true, Msg: "isdbgrid"}, model.MongoDBDetails{State: "mongos", Writable: true}, true},
		{"legacy primary", mongoHello{IsMaster: true, SetName: "rs0", Primary: "a:1"}, model.MongoDBDetails{State: "primary", Writable: true, ReplicaSet: "rs0", Primary: "a:1"}, true},
		{"arbiter", mongoHello{ArbiterOnly: true, SetName: "rs0"}, model.MongoDBDetails{State: "arbiter", ReplicaSet: "rs0"}, false},
		{"uninitialised replica set member", mongoHello{}, model.MongoDBDetails{State: "other"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.hello.details()
			assert.Equal(t, tc.want, *d)
			assert.Equal(t, tc.any, mongoStateMatches(config.MongoDBNodeStateAny, d))
			assert.False(t, mongoStateMatches(config.MongoDBNodeStateSecondary, d))
		})
	}
}

func TestMongoHelloDetails_ClipsServerStrings(t *testing.T) {
	long := strings.Repeat("é", 500) // 2 bytes each
	d := (&mongoHello{IsWritablePrimary: true, SetName: long, Primary: long}).details()
	assert.Equal(t, strings.Repeat("é", 64)+"...", d.ReplicaSet)
	assert.Equal(t, d.ReplicaSet, d.Primary)
	assert.Equal(t, "primary", d.State)

	exact := strings.Repeat("a", 128)
	assert.Equal(t, exact, mongoClip(exact))
	assert.Equal(t, exact+"...", mongoClip(exact+"b"))
	assert.Equal(t, strings.Repeat("a", 127)+"...", mongoClip(strings.Repeat("a", 127)+"é"))

	// The comparison with replica_set uses the full name, the message the clipped one.
	host, port := startFakeMongo(t, fakeMongo{hello: bson.D{{Key: "isWritablePrimary", Value: true}, {Key: "setName", Value: exact + "-tail"}}}, nil)
	r := runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, ReplicaSet: exact})
	assert.False(t, r.Success)
	assert.Contains(t, r.Detail, `replica set is "`+exact+`...", want`)
	assert.Less(t, len(r.Detail), 450)
}

func TestMongoDBChecker_ReplicaSet(t *testing.T) {
	host, port := startFakeMongo(t, fakeMongo{hello: mongoPrimary}, nil)

	r := runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, ReplicaSet: "rs0"})
	require.True(t, r.Success, r.Detail)
	d := mongoDetails(t, r)
	assert.Equal(t, "rs0", d.ReplicaSet)
	assert.Equal(t, "db1:27017", d.Primary)
	assert.True(t, d.Writable)

	r = runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, ReplicaSet: "rs1"})
	assert.False(t, r.Success)
	assert.Contains(t, r.Detail, `replica set is "rs0", want "rs1"`)
	assert.Equal(t, "primary", mongoDetails(t, r).State, "state is still reported")
}

func TestMongoDBChecker_IsMasterFallback(t *testing.T) {
	host, port := startFakeMongo(t, fakeMongo{hello: mongoSecondary, noHello: true}, nil)
	r := runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, NodeState: "secondary"})
	require.True(t, r.Success, r.Detail)
	assert.Equal(t, "secondary", mongoDetails(t, r).State)
}

func TestMongoDBChecker_Auth(t *testing.T) {
	host, port := startFakeMongo(t, fakeMongo{hello: mongoPrimary, user: "pathosd", password: "s3cret"}, nil)

	r := runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, User: "pathosd", Password: "s3cret", AuthSource: "admin"})
	assert.True(t, r.Success, r.Detail)

	r = runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, User: "pathosd", Password: "wr0ng-pass"})
	assert.False(t, r.Success)
	assert.False(t, r.TimedOut, "a rejected login is an answer, not a timeout: %s", r.Detail)
	assert.Contains(t, r.Detail, "auth")
	assert.NotContains(t, r.Detail, "wr0ng-pass", "password must not leak into details")
	assert.Nil(t, r.Details)

	r = runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port})
	assert.True(t, r.Success, "hello needs no authentication: %s", r.Detail)
}

func TestMongoDBChecker_TLS(t *testing.T) {
	cert, caPath := writeSelfSignedCert(t, "127.0.0.1")
	host, port := startFakeMongo(t, fakeMongo{hello: mongoStandalone}, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})

	t.Run("ca cert", func(t *testing.T) {
		r := runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, TLS: true, TLSCACert: caPath})
		assert.True(t, r.Success, r.Detail)
	})
	t.Run("insecure", func(t *testing.T) {
		r := runMongoCheck(t, config.MongoDBCheckConfig{Host: host, Port: port, TLS: true, TLSInsecure: true})
		assert.True(t, r.Success, r.Detail)
	})
	t.Run("server name mismatch", func(t *testing.T) {
		c, err := NewMongoDBChecker(&config.MongoDBCheckConfig{Host: host, Port: port, TLS: true, TLSCACert: caPath, TLSServerName: "other.example"})
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		assert.False(t, c.Check(ctx).Success)
	})
	t.Run("plaintext against tls listener", func(t *testing.T) {
		c, err := NewMongoDBChecker(&config.MongoDBCheckConfig{Host: host, Port: port})
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		assert.False(t, c.Check(ctx).Success)
	})
	t.Run("missing ca file", func(t *testing.T) {
		_, err := NewMongoDBChecker(&config.MongoDBCheckConfig{Host: host, Port: port, TLS: true, TLSCACert: "/nonexistent.pem"})
		require.Error(t, err)
	})
}

func TestMongoDBChecker_Unreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	require.NoError(t, ln.Close())

	c, err := NewMongoDBChecker(&config.MongoDBCheckConfig{Host: "127.0.0.1", Port: port})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	r := c.Check(ctx)
	assert.False(t, r.Success)
	assert.Contains(t, r.Detail, "connection refused")
	assert.Nil(t, r.Details)
	assert.Less(t, time.Since(start), 3*time.Second)
}
