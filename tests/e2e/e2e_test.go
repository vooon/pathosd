//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	e2eNamespace      = "pathosd-e2e"
	pathosdService    = "pathosd"
	pathosdRemotePort = 59179

	webVIPPrefix     = "10.100.1.1/32"
	dnsVIPPrefix     = "10.100.2.1/32"
	tcpVIPPrefix     = "10.100.3.1/32"
	udpVIPPrefix     = "10.100.4.1/32"
	httpsVIPPrefix   = "10.100.5.1/32"
	grpcVIPPrefix    = "10.100.6.1/32"
	ipv6VIPPrefix    = "2001:db8:100::1/128"
	squidVIPPrefix   = "10.100.7.1/32"
	prependVIPPrefix = "10.100.8.1/32"
	multiVIPPrefix   = "10.100.9.1/32"
	listenVIPPrefix  = "10.100.10.1/32"
	mysqlRWPrefix    = "10.100.11.1/32"
	mysqlROPrefix    = "10.100.11.2/32"
	pgRWPrefix       = "10.100.12.1/32"
	pgROPrefix       = "10.100.12.2/32"
	kafkaVIPPrefix   = "10.100.13.1/32"
	kafkaTopicPrefix = "10.100.13.2/32"
	kafkaSASLPrefix  = "10.100.13.3/32"
	mongoRWPrefix    = "10.100.14.1/32"
	mongoAuthPrefix  = "10.100.14.3/32"
	webVIPLockFile   = "/tmp/pathosd-web-vip-drain.lock"
)

var pathosdAPIBaseURL string
var communityValueRE = regexp.MustCompile(`\b\d+:\d+\b`)

// DaemonStatus is a minimal shape of /status used by e2e assertions.
type DaemonStatus struct {
	RouterID string       `json:"router_id"`
	ASN      uint32       `json:"asn"`
	Peers    []PeerStatus `json:"peers"`
	VIPs     []VIPStatus  `json:"vips"`
}

type PeerStatus struct {
	Name         string `json:"name"`
	Address      string `json:"address"`
	PeerASN      uint32 `json:"peer_asn"`
	SessionState string `json:"session_state"`
	Required     bool   `json:"required"`
}

type VIPStatus struct {
	Name            string `json:"name"`
	Prefix          string `json:"prefix"`
	State           int    `json:"state"`
	StateName       string `json:"state_name"`
	Health          int    `json:"health"`
	HealthName      string `json:"health_name"`
	ConsecutiveOK   int    `json:"consecutive_ok"`
	ConsecutiveFail int    `json:"consecutive_fail"`
	CheckType       string `json:"check_type"`
	ChecksPolicy    string `json:"checks_policy"`
	Checks          []struct {
		Name       string `json:"name"`
		Type       string `json:"type"`
		HealthName string `json:"health_name"`
	} `json:"checks"`
	// Prepend reporting (feat: announce policy).
	ASPathPrependBase int      `json:"as_path_prepend_base"`
	ASPathPrepend     int      `json:"as_path_prepend"`
	Communities       []string `json:"communities"`
}

func TestE2E(t *testing.T) {
	if _, err := exec.LookPath("kubectl"); err != nil {
		t.Skipf("kubectl not found in PATH: %v", err)
	}

	// Keep stack reusable for subsequent runs.
	t.Cleanup(func() {
		_, _ = kubectlNoFail("-n", e2eNamespace, "scale", "deployment/nginx", "--replicas=1")
		_, _ = kubectlNoFail("-n", e2eNamespace, "scale", "deployment/nginx-tls", "--replicas=1")
		_, _ = kubectlNoFail("-n", e2eNamespace, "scale", "deployment/coredns", "--replicas=1")
		_, _ = kubectlNoFail("-n", e2eNamespace, "scale", "deployment/syslog", "--replicas=1")
		_, _ = kubectlNoFail("-n", e2eNamespace, "scale", "deployment/etcd", "--replicas=1")
		_, _ = kubectlNoFail("-n", e2eNamespace, "scale", "deployment/ipv6-target", "--replicas=1")
		_, _ = kubectlNoFail("-n", e2eNamespace, "scale", "deployment/squid", "--replicas=1")
	})

	t.Run("pods_ready", func(t *testing.T) {
		waitForPodReady(t, e2eNamespace, "app=frr", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=bird", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=nginx", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=nginx-tls", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=coredns", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=syslog", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=etcd", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=ipv6-target", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=httpbin", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=squid", 120*time.Second)
		waitForPodReady(t, e2eNamespace, "app=mariadb", 240*time.Second)
		waitForPodReady(t, e2eNamespace, "app=postgres", 240*time.Second)
		waitForPodReady(t, e2eNamespace, "app=kafka", 240*time.Second)
		waitForPodReady(t, e2eNamespace, "app=mongodb", 240*time.Second)
		waitForPodReady(t, e2eNamespace, "app=mongodb-auth", 240*time.Second)
		waitForPodReady(t, e2eNamespace, "app=pathosd", 120*time.Second)
	})

	pathosdAPIBaseURL = startPortForward(t, e2eNamespace, pathosdService, pathosdRemotePort)

	t.Run("healthz", func(t *testing.T) {
		status, body := apiRequest(t, http.MethodGet, "/healthz", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, string(body), "ok")
	})

	t.Run("readyz_established", func(t *testing.T) {
		waitForCondition(t, "pathosd /readyz to report established required peers", 60*time.Second, 1*time.Second, func() bool {
			status, _, err := apiRequestNoFail(http.MethodGet, "/readyz", nil)
			return err == nil && status == http.StatusOK
		})
	})

	t.Run("vips_announced", func(t *testing.T) {
		// udp-vip may take a bit longer: socat starts after apk add (~5s).
		waitForCondition(t, "all VIPs announced", 60*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "web-vip") == "announced" &&
				vipStateFromStatus(status, "dns-vip") == "announced" &&
				vipStateFromStatus(status, "tcp-vip") == "announced" &&
				vipStateFromStatus(status, "udp-vip") == "announced" &&
				vipStateFromStatus(status, "https-vip") == "announced" &&
				vipStateFromStatus(status, "grpc-vip") == "announced" &&
				vipStateFromStatus(status, "ipv6-vip") == "announced" &&
				vipStateFromStatus(status, "squid-vip") == "announced" &&
				vipStateFromStatus(status, "prepend-vip") == "announced" &&
				vipStateFromStatus(status, "multi-vip") == "announced" &&
				vipStateFromStatus(status, "listen-vip") == "announced" &&
				vipStateFromStatus(status, "kafka-vip") == "announced" &&
				vipStateFromStatus(status, "kafka-sasl-vip") == "announced" &&
				vipStateFromStatus(status, "mongodb-auth-vip") == "announced"
		})
	})

	// kafka-topic-vip requires topic "e2e" with a leader per partition. The
	// broker starts without it, so the VIP is withdrawn until the test
	// creates the topic.
	t.Run("kafka_topic_vip_follows_topic", func(t *testing.T) {
		type kafkaResult struct {
			Success bool   `json:"success"`
			Detail  string `json:"detail"`
			Details struct {
				ClusterID  string `json:"cluster_id"`
				Brokers    int    `json:"brokers"`
				Topic      string `json:"topic"`
				Partitions int    `json:"partitions"`
				Leaderless int    `json:"partitions_without_leader"`
			} `json:"details"`
		}
		trigger := func() kafkaResult {
			code, body, err := apiRequestNoFail(http.MethodPost, "/api/v1/vips/kafka-topic-vip/check", nil)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, code, string(body))
			var payload struct {
				Result kafkaResult `json:"result"`
			}
			require.NoError(t, json.Unmarshal(body, &payload))
			return payload.Result
		}

		status, err := getPathosdStatusNoFail()
		require.NoError(t, err)
		assert.Equal(t, "withdrawn", vipStateFromStatus(status, "kafka-topic-vip"))
		before := trigger()
		assert.False(t, before.Success)
		assert.Contains(t, before.Detail, `topic "e2e"`)
		assert.Equal(t, 1, before.Details.Brokers, "broker metadata is reported even when the topic is missing")
		routes := frrRoutes(t)
		_, ok := routes[kafkaTopicPrefix]
		assert.False(t, ok, "FRR must not have the kafka-topic-vip route yet")

		kubectl(t, "-n", e2eNamespace, "exec", "deploy/kafka", "--",
			"/opt/kafka/bin/kafka-topics.sh", "--create", "--topic", "e2e", "--partitions", "2", "--bootstrap-server", "localhost:9092")

		waitForCondition(t, "kafka-topic-vip announced after topic creation", 60*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			return err == nil && vipStateFromStatus(status, "kafka-topic-vip") == "announced"
		})
		after := trigger()
		assert.True(t, after.Success, after.Detail)
		assert.Equal(t, "e2e", after.Details.Topic)
		assert.Equal(t, 2, after.Details.Partitions)
		assert.Equal(t, 0, after.Details.Leaderless)
		assert.Equal(t, "4L6g3nShT-eMCtK--X86sw", after.Details.ClusterID)
		waitForCondition(t, "FRR has kafka-topic-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, ok := routes[kafkaTopicPrefix]
			return ok
		})
	})

	t.Run("kafka_down_withdraws_all_kafka_vips", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "kafka", 0)
		waitForCondition(t, "kafka VIPs withdrawn", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "kafka-vip") == "withdrawn" &&
				vipStateFromStatus(status, "kafka-topic-vip") == "withdrawn" &&
				vipStateFromStatus(status, "kafka-sasl-vip") == "withdrawn"
		})
		waitForCondition(t, "FRR drops the kafka routes", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			for _, p := range []string{kafkaVIPPrefix, kafkaTopicPrefix, kafkaSASLPrefix} {
				if _, ok := routes[p]; ok {
					return false
				}
			}
			return true
		})
	})

	// The restarted broker has fresh storage: the plain and SASL VIPs come
	// back, kafka-topic-vip stays withdrawn because the topic is gone.
	t.Run("kafka_up_recovers_except_topic", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "kafka", 1)
		waitForPodReady(t, e2eNamespace, "app=kafka", 240*time.Second)
		waitForCondition(t, "kafka-vip and kafka-sasl-vip announced", 90*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "kafka-vip") == "announced" &&
				vipStateFromStatus(status, "kafka-sasl-vip") == "announced"
		})
		status, err := getPathosdStatusNoFail()
		require.NoError(t, err)
		assert.Equal(t, "withdrawn", vipStateFromStatus(status, "kafka-topic-vip"))
	})

	// mongodb-rw-vip requires a primary of rs0. mongod starts with --replSet
	// but without a replica set config, so it is neither primary nor
	// secondary until the test initiates the set.
	t.Run("mongodb_rw_vip_follows_replica_set_state", func(t *testing.T) {
		type mongoResult struct {
			Success bool   `json:"success"`
			Detail  string `json:"detail"`
			Details struct {
				State      string `json:"state"`
				Writable   bool   `json:"writable"`
				ReplicaSet string `json:"replica_set"`
			} `json:"details"`
		}
		trigger := func(vip string) mongoResult {
			code, body, err := apiRequestNoFail(http.MethodPost, "/api/v1/vips/"+vip+"/check", nil)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, code, string(body))
			var payload struct {
				Result mongoResult `json:"result"`
			}
			require.NoError(t, json.Unmarshal(body, &payload))
			return payload.Result
		}

		status, err := getPathosdStatusNoFail()
		require.NoError(t, err)
		assert.Equal(t, "withdrawn", vipStateFromStatus(status, "mongodb-rw-vip"))
		assert.Equal(t, "withdrawn", vipStateFromStatus(status, "mongodb-ro-vip"))
		before := trigger("mongodb-rw-vip")
		assert.False(t, before.Success)
		assert.Contains(t, before.Detail, "node is other, want primary")
		assert.Equal(t, "other", before.Details.State)
		routes := frrRoutes(t)
		_, ok := routes[mongoRWPrefix]
		assert.False(t, ok, "FRR must not have the mongodb-rw-vip route yet")

		auth := trigger("mongodb-auth-vip")
		assert.True(t, auth.Success, auth.Detail)
		assert.Equal(t, "standalone", auth.Details.State)

		kubectl(t, "-n", e2eNamespace, "exec", "deploy/mongodb", "--",
			"mongosh", "--quiet", "--eval", `rs.initiate({_id: "rs0", members: [{_id: 0, host: "localhost:27017"}]})`)

		waitForCondition(t, "mongodb-rw-vip announced after rs.initiate", 60*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			return err == nil && vipStateFromStatus(status, "mongodb-rw-vip") == "announced"
		})
		after := trigger("mongodb-rw-vip")
		assert.True(t, after.Success, after.Detail)
		assert.Equal(t, "primary", after.Details.State)
		assert.True(t, after.Details.Writable)
		assert.Equal(t, "rs0", after.Details.ReplicaSet)
		waitForCondition(t, "FRR has mongodb-rw-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, ok := routes[mongoRWPrefix]
			return ok
		})

		ro := trigger("mongodb-ro-vip")
		assert.False(t, ro.Success)
		assert.Contains(t, ro.Detail, "node is primary, want secondary")
		status, err = getPathosdStatusNoFail()
		require.NoError(t, err)
		assert.Equal(t, "withdrawn", vipStateFromStatus(status, "mongodb-ro-vip"))
	})

	t.Run("mongodb_down_withdraws_and_recovers", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "mongodb-auth", 0)
		waitForCondition(t, "mongodb-auth-vip withdrawn", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			return err == nil && vipStateFromStatus(status, "mongodb-auth-vip") == "withdrawn"
		})
		waitForCondition(t, "FRR drops the mongodb-auth-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, ok := routes[mongoAuthPrefix]
			return !ok
		})

		scaleDeploy(t, e2eNamespace, "mongodb-auth", 1)
		waitForPodReady(t, e2eNamespace, "app=mongodb-auth", 240*time.Second)
		waitForCondition(t, "mongodb-auth-vip announced again", 90*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			return err == nil && vipStateFromStatus(status, "mongodb-auth-vip") == "announced"
		})
	})

	// SQL primary/replica routing. Each database pod runs pathosd as a
	// sidecar with one shared config per engine: the read-write VIP is
	// announced only where the server accepts writes, the read-only VIP from
	// every pod that answers queries. FRR therefore has one path for *-rw
	// (the primary's pod IP) and two for *-ro.
	sqlEngines := []struct {
		app, rw, ro, rwVIP, rwQuery string
	}{
		{"mariadb", mysqlRWPrefix, mysqlROPrefix, "mysql-rw", "writable"},
		{"postgres", pgRWPrefix, pgROPrefix, "pg-rw", "primary"},
	}

	t.Run("sql_rw_from_primary_ro_from_both", func(t *testing.T) {
		for _, db := range sqlEngines {
			primary := podIP(t, "app="+db.app+",role=primary")
			replica := podIP(t, "app="+db.app+",role=replica")
			waitForFRRNextHops(t, db.app+" rw", db.rw, []string{primary})
			waitForFRRNextHops(t, db.app+" ro", db.ro, []string{primary, replica})
		}
	})

	// The same rw check passes on the primary and fails on the replica; the
	// trigger response shows the per-query outcome on each sidecar.
	t.Run("sql_trigger_details_primary_vs_replica", func(t *testing.T) {
		type sqlResult struct {
			Success bool   `json:"success"`
			Detail  string `json:"detail"`
			Details struct {
				Queries []struct {
					Name   string `json:"name"`
					Rows   int    `json:"rows"`
					Passed bool   `json:"passed"`
				} `json:"queries"`
			} `json:"details"`
		}
		trigger := func(baseURL, vip string) sqlResult {
			code, body, err := apiRequestAbsoluteNoFail(baseURL, http.MethodPost, "/api/v1/vips/"+vip+"/check", nil)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, code, string(body))
			var payload struct {
				Result sqlResult `json:"result"`
			}
			require.NoError(t, json.Unmarshal(body, &payload))
			return payload.Result
		}
		for _, db := range sqlEngines {
			primaryAPI := startPortForward(t, e2eNamespace, db.app+"-primary", 59179)
			replicaAPI := startPortForward(t, e2eNamespace, db.app+"-replica", 59179)

			onPrimary := trigger(primaryAPI, db.rwVIP)
			assert.True(t, onPrimary.Success, "%s primary: %s", db.app, onPrimary.Detail)
			require.Len(t, onPrimary.Details.Queries, 1)
			assert.Equal(t, db.rwQuery, onPrimary.Details.Queries[0].Name)
			assert.True(t, onPrimary.Details.Queries[0].Passed)
			assert.Equal(t, 1, onPrimary.Details.Queries[0].Rows)

			onReplica := trigger(replicaAPI, db.rwVIP)
			assert.False(t, onReplica.Success, "%s replica must not pass the rw check", db.app)
			assert.Contains(t, onReplica.Detail, "query "+db.rwQuery+": result_jq is not true: false")
			require.Len(t, onReplica.Details.Queries, 1)
			assert.False(t, onReplica.Details.Queries[0].Passed)
		}
	})

	t.Run("sql_replica_down_ro_single_path", func(t *testing.T) {
		for _, db := range sqlEngines {
			primary := podIP(t, "app="+db.app+",role=primary")
			scaleDeploy(t, e2eNamespace, db.app+"-replica", 0)
			waitForFRRNextHops(t, db.app+" ro without replica", db.ro, []string{primary})
			waitForFRRNextHops(t, db.app+" rw unaffected", db.rw, []string{primary})

			scaleDeploy(t, e2eNamespace, db.app+"-replica", 1)
			waitForPodReady(t, e2eNamespace, "app="+db.app+",role=replica", 240*time.Second)
			replica := podIP(t, "app="+db.app+",role=replica")
			waitForFRRNextHops(t, db.app+" ro with new replica", db.ro, []string{primary, replica})
			waitForFRRNextHops(t, db.app+" rw still primary only", db.rw, []string{primary})
		}
	})

	// A failover tool demotes the MariaDB primary by flipping read_only; the
	// server keeps serving reads, so only the rw VIP moves.
	t.Run("mariadb_primary_read_only_withdraws_rw", func(t *testing.T) {
		primary := podIP(t, "app=mariadb,role=primary")
		replica := podIP(t, "app=mariadb,role=replica")
		mariadbPrimarySQL := func(stmt string) {
			kubectl(t, "-n", e2eNamespace, "exec", "deploy/mariadb-primary", "-c", "mariadb", "--",
				"mariadb", "-uroot", "-pe2e-root", "-e", stmt)
		}
		mariadbPrimarySQL("SET GLOBAL read_only=1")
		waitForFRRNextHops(t, "mysql-rw withdrawn", mysqlRWPrefix, nil)
		waitForFRRNextHops(t, "mysql-ro keeps both", mysqlROPrefix, []string{primary, replica})

		mariadbPrimarySQL("SET GLOBAL read_only=0")
		waitForFRRNextHops(t, "mysql-rw back on the primary", mysqlRWPrefix, []string{primary})
	})

	// The PostgreSQL primary disappears: the rw VIP is withdrawn while the
	// standby keeps serving reads. The restarted primary is a fresh cluster,
	// which the standby's caught-up condition tolerates.
	t.Run("postgres_primary_down_withdraws_rw", func(t *testing.T) {
		replica := podIP(t, "app=postgres,role=replica")
		scaleDeploy(t, e2eNamespace, "postgres-primary", 0)
		waitForFRRNextHops(t, "pg-rw withdrawn", pgRWPrefix, nil)
		waitForFRRNextHops(t, "pg-ro served by the standby", pgROPrefix, []string{replica})

		scaleDeploy(t, e2eNamespace, "postgres-primary", 1)
		waitForPodReady(t, e2eNamespace, "app=postgres,role=primary", 240*time.Second)
		primary := podIP(t, "app=postgres,role=primary")
		waitForFRRNextHops(t, "pg-rw back on the new primary", pgRWPrefix, []string{primary})
		waitForFRRNextHops(t, "pg-ro from both again", pgROPrefix, []string{primary, replica})
	})

	// listen-vip: the tcp listen check finds pathosd's own API socket, the
	// udp one finds nothing on 4739; "any" announces the VIP.
	t.Run("listen_vip_checks", func(t *testing.T) {
		status, err := getPathosdStatusNoFail()
		require.NoError(t, err)
		vip := vipFromStatus(t, status, "listen-vip")
		require.Len(t, vip.Checks, 2)
		assert.Equal(t, "listen", vip.Checks[0].Type)
		assert.Equal(t, "healthy", vip.Checks[0].HealthName, "api")
		assert.Equal(t, "unknown", vip.Checks[1].HealthName, "ipfix never passed, so it stays unknown")

		code, body, err := apiRequestNoFail(http.MethodPost, "/api/v1/vips/listen-vip/check", nil)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, code, string(body))
		var payload struct {
			Results map[string]struct {
				Success bool   `json:"success"`
				Detail  string `json:"detail"`
				Details struct {
					Sockets []string `json:"sockets"`
				} `json:"details"`
			} `json:"results"`
		}
		require.NoError(t, json.Unmarshal(body, &payload))
		assert.True(t, payload.Results["api"].Success, payload.Results["api"].Detail)
		assert.NotEmpty(t, payload.Results["api"].Details.Sockets)
		assert.False(t, payload.Results["ipfix"].Success)
		assert.Contains(t, payload.Results["ipfix"].Detail, "no socket bound")

		routes, err := frrRoutesNoFail()
		require.NoError(t, err)
		_, ok := routes[listenVIPPrefix]
		assert.True(t, ok, "FRR has listen-vip route")
	})

	// multi-vip has an http check (nginx) and a dns check (coredns) combined
	// by the expression "http || dns"; /status must expose both.
	t.Run("multi_vip_status_lists_checks", func(t *testing.T) {
		status, err := getPathosdStatusNoFail()
		require.NoError(t, err)
		vip := vipFromStatus(t, status, "multi-vip")
		assert.Equal(t, "http || dns", vip.ChecksPolicy)
		assert.Equal(t, "http || dns", vip.CheckType)
		require.Len(t, vip.Checks, 2)
		assert.Equal(t, "http", vip.Checks[0].Name)
		assert.Equal(t, "dns", vip.Checks[1].Name)
		assert.Equal(t, "healthy", vip.Checks[0].HealthName)
		assert.Equal(t, "healthy", vip.Checks[1].HealthName)

		// Trigger runs both checks and reports them by name.
		code, body, err := apiRequestNoFail(http.MethodPost, "/api/v1/vips/multi-vip/check", nil)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, code, string(body))
		var payload struct {
			Result  struct{ Success bool }            `json:"result"`
			Results map[string]struct{ Success bool } `json:"results"`
		}
		require.NoError(t, json.Unmarshal(body, &payload))
		assert.True(t, payload.Result.Success)
		assert.Len(t, payload.Results, 2)
		assert.True(t, payload.Results["http"].Success)
		assert.True(t, payload.Results["dns"].Success)
	})

	t.Run("frr_receives_routes", func(t *testing.T) {
		waitForCondition(t, "FRR receives all routes", 45*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, webOK := routes[webVIPPrefix]
			_, dnsOK := routes[dnsVIPPrefix]
			_, tcpOK := routes[tcpVIPPrefix]
			_, udpOK := routes[udpVIPPrefix]
			_, httpsOK := routes[httpsVIPPrefix]
			_, grpcOK := routes[grpcVIPPrefix]
			_, squidOK := routes[squidVIPPrefix]
			_, prependOK := routes[prependVIPPrefix]
			return webOK && dnsOK && tcpOK && udpOK && httpsOK && grpcOK && squidOK && prependOK
		})

		routes := frrRoutes(t)
		webPath := firstRoutePath(t, routes, webVIPPrefix)
		dnsPath := firstRoutePath(t, routes, dnsVIPPrefix)
		tcpPath := firstRoutePath(t, routes, tcpVIPPrefix)
		udpPath := firstRoutePath(t, routes, udpVIPPrefix)
		httpsPath := firstRoutePath(t, routes, httpsVIPPrefix)
		grpcPath := firstRoutePath(t, routes, grpcVIPPrefix)
		squidPath := firstRoutePath(t, routes, squidVIPPrefix)

		assert.Equal(t, 1, countASN(extractASPath(webPath), "65100"), "plain announce must carry the local ASN once")
		assert.Equal(t, 1, countASN(extractASPath(dnsPath), "65100"), "plain announce must carry the local ASN once")
		assert.Equal(t, 1, countASN(extractASPath(tcpPath), "65100"), "plain announce must carry the local ASN once")
		assert.Equal(t, 1, countASN(extractASPath(udpPath), "65100"), "plain announce must carry the local ASN once")
		assert.Equal(t, 1, countASN(extractASPath(httpsPath), "65100"), "plain announce must carry the local ASN once")
		assert.Equal(t, 1, countASN(extractASPath(grpcPath), "65100"), "plain announce must carry the local ASN once")
		assert.Equal(t, 1, countASN(extractASPath(squidPath), "65100"), "plain announce must carry the local ASN once")

		// prepend-vip: announce.as_path_prepend=2 adds two hops on top of
		// the eBGP export hop, and announce.communities is attached.
		prependPrefixPath := frrPrefixPath(t, prependVIPPrefix)
		assert.Equal(t, 3, countASN(extractASPath(prependPrefixPath), "65100"), "healthy announce must carry 1 + announce.as_path_prepend hops")
		assert.Contains(t, extractCommunity(prependPrefixPath), "65100:100")
		assert.NotContains(t, extractCommunity(prependPrefixPath), "65100:666")

		// /status reports the base and the effective prepend.
		status, err := getPathosdStatusNoFail()
		require.NoError(t, err)
		prependVIP := vipFromStatus(t, status, "prepend-vip")
		assert.Equal(t, 2, prependVIP.ASPathPrependBase)
		assert.Equal(t, 2, prependVIP.ASPathPrepend)
		assert.Equal(t, []string{"65100:100"}, prependVIP.Communities)
		webVIP := vipFromStatus(t, status, "web-vip")
		assert.Equal(t, 0, webVIP.ASPathPrependBase)
		assert.Equal(t, 0, webVIP.ASPathPrepend)
	})

	// bird3 is the IPv6-capable MP-BGP peer. GitHub Actions runner pods have no
	// IPv6, so BIRD cannot hold the IPv6 route in its table; instead validate the
	// IPv6 origin path end-to-end: the IPv6 VIP is announced by pathosd and the
	// bird peer session carrying IPv6 unicast is established.
	t.Run("bird_ipv6_peer_established", func(t *testing.T) {
		waitForCondition(t, "bird IPv6 peer established and ipv6-vip announced", 45*time.Second, 1*time.Second, func() bool {
			if !birdPeerEstablished() {
				return false
			}
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "ipv6-vip") == "announced"
		})
	})

	t.Run("ipv6_target_down_ipv6_vip_withdrawn", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "ipv6-target", 0)

		waitForCondition(t, "ipv6-vip withdrawn when ipv6-target is down", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "ipv6-vip") == "withdrawn" &&
				vipStateFromStatus(status, "web-vip") == "announced"
		})
	})

	t.Run("ipv6_target_up_ipv6_vip_recovers", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "ipv6-target", 1)
		waitForPodReady(t, e2eNamespace, "app=ipv6-target", 120*time.Second)

		waitForCondition(t, "ipv6-vip recovers to announced", 45*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "ipv6-vip") == "announced"
		})
	})

	// squid-vip validates the Squid forward proxy: the HTTP check targets
	// httpbin.org through the proxy and expects HTTP 201. Scaling squid to 0
	// makes the check fail (proxy unreachable) and withdraws the VIP.
	t.Run("squid_vip_announced", func(t *testing.T) {
		waitForCondition(t, "squid-vip announced via working proxy", 60*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "squid-vip") == "announced"
		})
	})

	t.Run("squid_down_squid_vip_withdrawn", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "squid", 0)

		waitForCondition(t, "squid-vip withdrawn when squid is down", 45*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "squid-vip") == "withdrawn" &&
				vipStateFromStatus(status, "web-vip") == "announced"
		})

		waitForCondition(t, "FRR withdraws squid-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, squidExists := routes[squidVIPPrefix]
			return !squidExists
		})
	})

	t.Run("squid_up_squid_vip_recovers", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "squid", 1)
		waitForPodReady(t, e2eNamespace, "app=squid", 120*time.Second)

		waitForCondition(t, "squid-vip recovers to announced", 60*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "squid-vip") == "announced"
		})

		waitForCondition(t, "FRR receives squid-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, squidOK := routes[squidVIPPrefix]
			return squidOK
		})
	})

	// bfd_config_accepted verifies that enabling BFD on a BGP neighbor does
	// not prevent the session from establishing or VIPs from being announced.
	// GoBGP 4.5 stores BFD config in the API but has no BFD state machine,
	// so no BFD packets are sent; the session is maintained by BGP hold timers.
	t.Run("bfd_config_accepted", func(t *testing.T) {
		status, err := getPathosdStatusNoFail()
		require.NoError(t, err)

		// BGP peer must be established despite BFD being configured.
		var frrPeer *PeerStatus
		for i := range status.Peers {
			if status.Peers[i].Name == "frr" {
				frrPeer = &status.Peers[i]
				break
			}
		}
		require.NotNil(t, frrPeer, "frr peer not found in /status")
		assert.Equal(t, "established", frrPeer.SessionState,
			"frr peer should be established even with BFD config present")

		// All VIPs must remain announced.
		assert.Equal(t, "announced", vipStateFromStatus(status, "prepend-vip"))
		assert.Equal(t, "announced", vipStateFromStatus(status, "web-vip"))
		assert.Equal(t, "announced", vipStateFromStatus(status, "dns-vip"))
		assert.Equal(t, "announced", vipStateFromStatus(status, "tcp-vip"))
		assert.Equal(t, "announced", vipStateFromStatus(status, "udp-vip"))
		assert.Equal(t, "announced", vipStateFromStatus(status, "https-vip"))
		assert.Equal(t, "announced", vipStateFromStatus(status, "grpc-vip"))
		assert.Equal(t, "announced", vipStateFromStatus(status, "ipv6-vip"))
		assert.Equal(t, "announced", vipStateFromStatus(status, "squid-vip"))
	})

	t.Run("web_vip_lock_file_pessimized", func(t *testing.T) {
		t.Cleanup(func() {
			_, _ = pathosdExecNoFail("rm -f " + webVIPLockFile)
		})

		pathosdExec(t, "rm -f "+webVIPLockFile)
		pathosdExec(t, "touch "+webVIPLockFile)

		waitForCondition(t, "web-vip pessimized by lower_priority_file while healthy", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "web-vip") == "pessimized" &&
				vipHealthFromStatus(status, "web-vip") == "healthy" &&
				vipStateFromStatus(status, "dns-vip") == "announced"
		})

		webPrefixPath := frrPrefixPath(t, webVIPPrefix)
		assert.GreaterOrEqual(t, countASN(extractASPath(webPrefixPath), "65100"), 6)
		assert.Contains(t, extractCommunity(webPrefixPath), "65100:666")

		pathosdExec(t, "rm -f "+webVIPLockFile)

		waitForCondition(t, "web-vip recovers to announced after lower_priority_file removal", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "web-vip") == "announced" &&
				vipStateFromStatus(status, "dns-vip") == "announced"
		})
	})

	t.Run("nginx_down_web_vip_pessimized", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "nginx", 0)

		// udp-vip checks syslog (independent of nginx) so it remains announced.
		waitForCondition(t, "web-vip pessimized, tcp-vip withdrawn, dns-vip and udp-vip remain announced", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "web-vip") == "pessimized" &&
				vipStateFromStatus(status, "prepend-vip") == "pessimized" &&
				vipStateFromStatus(status, "tcp-vip") == "withdrawn" &&
				vipStateFromStatus(status, "dns-vip") == "announced" &&
				vipStateFromStatus(status, "udp-vip") == "announced"
		})

		// "http || dns": the http check is unhealthy but dns keeps multi-vip up.
		waitForCondition(t, "multi-vip http check unhealthy, VIP still announced", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			vip := vipFromStatus(t, status, "multi-vip")
			return vip.StateName == "announced" && len(vip.Checks) == 2 &&
				vip.Checks[0].HealthName == "unhealthy" && vip.Checks[1].HealthName == "healthy"
		})
	})

	t.Run("frr_prepend_vip_pessimized_sums_prepends", func(t *testing.T) {
		// announce (2) + lower_priority (3) + the eBGP export hop = 6 hops,
		// and both community sets are present.
		waitForCondition(t, "FRR shows base + lower_priority prepends for prepend-vip", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			path, ok := firstRoutePathNoFail(routes, prependVIPPrefix)
			if !ok {
				return false
			}
			return countASN(extractASPath(path), "65100") == 6
		})

		prependPrefixPath := frrPrefixPath(t, prependVIPPrefix)
		assert.Equal(t, 6, countASN(extractASPath(prependPrefixPath), "65100"))
		communities := extractCommunity(prependPrefixPath)
		assert.Contains(t, communities, "65100:100", "announce community must survive pessimization")
		assert.Contains(t, communities, "65100:666", "lower_priority community must be added")

		status, err := getPathosdStatusNoFail()
		require.NoError(t, err)
		prependVIP := vipFromStatus(t, status, "prepend-vip")
		assert.Equal(t, 2, prependVIP.ASPathPrependBase, "base is static")
		assert.Equal(t, 5, prependVIP.ASPathPrepend, "effective = base + lower_priority")
		assert.ElementsMatch(t, []string{"65100:100", "65100:666"}, prependVIP.Communities)

		// The priority metric reports the effective prepend count.
		_, body := apiRequest(t, http.MethodGet, "/metrics", nil)
		assert.Regexp(t, `pathosd_vip_priority_status\{nlri="10.100.8.1/32",vip="prepend-vip"\} 5\b`, string(body))
		assert.Regexp(t, `pathosd_vip_priority_status\{nlri="10.100.1.1/32",vip="web-vip"\} 6\b`, string(body))
	})

	t.Run("frr_pessimized_route", func(t *testing.T) {
		waitForCondition(t, "FRR shows prepended AS path for web-vip", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			path, ok := firstRoutePathNoFail(routes, webVIPPrefix)
			if !ok {
				return false
			}
			return countASN(extractASPath(path), "65100") >= 6
		})

		routes := frrRoutes(t)
		webPath := firstRoutePath(t, routes, webVIPPrefix)
		webPrefixPath := frrPrefixPath(t, webVIPPrefix)
		extractedASPath := extractASPath(webPrefixPath)
		extractedCommunity := extractCommunity(webPrefixPath)

		assert.GreaterOrEqual(t, countASN(extractedASPath, "65100"), 6)
		if !assert.Contains(t, extractedCommunity, "65100:666", "extracted community=%q", extractedCommunity) {
			t.Logf("selected web-vip path from show ... unicast json:\n%s", prettyJSON(webPath))
			t.Logf("selected web-vip path from show ... unicast <prefix> json:\n%s", prettyJSON(webPrefixPath))
			t.Logf("all web-vip paths JSON:\n%s", prettyJSON(routes[webVIPPrefix]))
			t.Logf("raw FRR web-vip JSON:\n%s", frrShowBGPPrefix(t, webVIPPrefix))
			t.Logf("raw FRR full BGP JSON:\n%s", frrShowBGP(t))
		}

		// tcp-vip route should be withdrawn from FRR while nginx is down.
		_, tcpExists := routes[tcpVIPPrefix]
		assert.False(t, tcpExists, "tcp-vip route should be withdrawn from FRR when nginx is down")

		// udp-vip checks syslog — unaffected by nginx being down.
		_, udpOK := routes[udpVIPPrefix]
		assert.True(t, udpOK, "udp-vip route should remain in FRR when nginx is down")
	})

	t.Run("nginx_up_web_vip_recovers", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "nginx", 1)
		waitForPodReady(t, e2eNamespace, "app=nginx", 120*time.Second)

		waitForCondition(t, "web-vip and tcp-vip recover to announced", 45*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "web-vip") == "announced" &&
				vipStateFromStatus(status, "tcp-vip") == "announced" &&
				vipStateFromStatus(status, "prepend-vip") == "announced" &&
				vipStateFromStatus(status, "udp-vip") == "announced"
		})

		waitForCondition(t, "FRR shows prepend-vip back at base prepend", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			path, ok := firstRoutePathNoFail(routes, prependVIPPrefix)
			return ok && countASN(extractASPath(path), "65100") == 3
		})
	})

	t.Run("coredns_down_dns_vip_withdrawn", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "coredns", 0)

		// udp-vip checks syslog (not coredns) so it remains announced.
		waitForCondition(t, "dns-vip withdrawn, web-vip, tcp-vip and udp-vip remain announced", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "dns-vip") == "withdrawn" &&
				vipStateFromStatus(status, "web-vip") == "announced" &&
				vipStateFromStatus(status, "tcp-vip") == "announced" &&
				vipStateFromStatus(status, "udp-vip") == "announced" &&
				vipStateFromStatus(status, "multi-vip") == "announced"
		})
	})

	// With coredns still down, taking nginx down too fails both checks of
	// multi-vip, so "http || dns" withdraws it; nginx back announces it again
	// while dns is still unhealthy.
	t.Run("multi_vip_withdrawn_only_when_both_checks_fail", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "nginx", 0)

		waitForCondition(t, "multi-vip withdrawn with nginx and coredns down", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "multi-vip") == "withdrawn"
		})

		waitForCondition(t, "FRR withdraws multi-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, ok := routes[multiVIPPrefix]
			return !ok
		})

		scaleDeploy(t, e2eNamespace, "nginx", 1)
		waitForPodReady(t, e2eNamespace, "app=nginx", 120*time.Second)

		waitForCondition(t, "multi-vip announced again via http only", 45*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			vip := vipFromStatus(t, status, "multi-vip")
			return vip.StateName == "announced" && len(vip.Checks) == 2 &&
				vip.Checks[0].HealthName == "healthy" && vip.Checks[1].HealthName == "unhealthy" &&
				vipStateFromStatus(status, "web-vip") == "announced" &&
				vipStateFromStatus(status, "tcp-vip") == "announced"
		})
	})

	t.Run("frr_route_withdrawn", func(t *testing.T) {
		waitForCondition(t, "FRR withdraws dns-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, webOK := routes[webVIPPrefix]
			_, tcpOK := routes[tcpVIPPrefix]
			_, udpOK := routes[udpVIPPrefix]
			_, dnsExists := routes[dnsVIPPrefix]
			return webOK && tcpOK && udpOK && !dnsExists
		})

		routes := frrRoutes(t)
		_, webOK := routes[webVIPPrefix]
		_, dnsExists := routes[dnsVIPPrefix]
		_, tcpOK := routes[tcpVIPPrefix]
		_, udpOK := routes[udpVIPPrefix]
		assert.True(t, webOK, "web-vip route should remain present")
		assert.False(t, dnsExists, "dns-vip route should be withdrawn")
		assert.True(t, tcpOK, "tcp-vip route should remain present")
		assert.True(t, udpOK, "udp-vip route should remain present")
	})

	t.Run("coredns_up_dns_vip_recovers", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "coredns", 1)
		waitForPodReady(t, e2eNamespace, "app=coredns", 120*time.Second)

		waitForCondition(t, "all VIPs recover to announced", 45*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "dns-vip") == "announced" &&
				vipStateFromStatus(status, "web-vip") == "announced" &&
				vipStateFromStatus(status, "tcp-vip") == "announced" &&
				vipStateFromStatus(status, "udp-vip") == "announced"
		})
	})

	t.Run("syslog_down_udp_vip_withdrawn", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "syslog", 0)

		// When the syslog pod is gone the headless Service DNS returns no records.
		// net.Dial("udp", "syslog...:514") fails immediately → check fails → withdrawn.
		// Allow extra time for DNS TTL expiry (up to ~30s) + fall threshold (6s).
		waitForCondition(t, "udp-vip withdrawn, other VIPs remain announced", 60*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "udp-vip") == "withdrawn" &&
				vipStateFromStatus(status, "web-vip") == "announced" &&
				vipStateFromStatus(status, "dns-vip") == "announced" &&
				vipStateFromStatus(status, "tcp-vip") == "announced"
		})

		waitForCondition(t, "FRR withdraws udp-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, udpExists := routes[udpVIPPrefix]
			return !udpExists
		})
	})

	t.Run("syslog_up_udp_vip_recovers", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "syslog", 1)
		waitForPodReady(t, e2eNamespace, "app=syslog", 120*time.Second)

		// Extra time: apk add socat (~5s) + DNS propagation + rise threshold.
		waitForCondition(t, "udp-vip recovers to announced", 60*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "udp-vip") == "announced"
		})

		waitForCondition(t, "FRR receives udp-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, udpOK := routes[udpVIPPrefix]
			return udpOK
		})
	})

	t.Run("nginx_tls_down_https_vip_withdrawn", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "nginx-tls", 0)

		waitForCondition(t, "https-vip withdrawn when nginx-tls is down", 30*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "https-vip") == "withdrawn" &&
				vipStateFromStatus(status, "web-vip") == "announced"
		})

		waitForCondition(t, "FRR withdraws https-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, httpsExists := routes[httpsVIPPrefix]
			return !httpsExists
		})
	})

	t.Run("nginx_tls_up_https_vip_recovers", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "nginx-tls", 1)
		waitForPodReady(t, e2eNamespace, "app=nginx-tls", 120*time.Second)

		waitForCondition(t, "https-vip recovers to announced", 45*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "https-vip") == "announced"
		})

		waitForCondition(t, "FRR receives https-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, httpsOK := routes[httpsVIPPrefix]
			return httpsOK
		})
	})

	t.Run("etcd_down_grpc_vip_withdrawn", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "etcd", 0)

		// Headless Service DNS returns no records when no pods are running,
		// so the gRPC dial fails immediately.
		waitForCondition(t, "grpc-vip withdrawn, other VIPs remain announced", 45*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "grpc-vip") == "withdrawn" &&
				vipStateFromStatus(status, "web-vip") == "announced" &&
				vipStateFromStatus(status, "dns-vip") == "announced"
		})

		waitForCondition(t, "FRR withdraws grpc-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, grpcExists := routes[grpcVIPPrefix]
			return !grpcExists
		})
	})

	t.Run("etcd_up_grpc_vip_recovers", func(t *testing.T) {
		scaleDeploy(t, e2eNamespace, "etcd", 1)
		waitForPodReady(t, e2eNamespace, "app=etcd", 120*time.Second)

		waitForCondition(t, "grpc-vip recovers to announced", 45*time.Second, 1*time.Second, func() bool {
			status, err := getPathosdStatusNoFail()
			if err != nil {
				return false
			}
			return vipStateFromStatus(status, "grpc-vip") == "announced"
		})

		waitForCondition(t, "FRR receives grpc-vip route", 30*time.Second, 1*time.Second, func() bool {
			routes, err := frrRoutesNoFail()
			if err != nil {
				return false
			}
			_, grpcOK := routes[grpcVIPPrefix]
			return grpcOK
		})
	})

	t.Run("metrics_endpoint", func(t *testing.T) {
		status, body := apiRequest(t, http.MethodGet, "/metrics", nil)
		require.Equal(t, http.StatusOK, status)

		metricsText := string(body)
		assert.Contains(t, metricsText, "pathosd_check_duration_seconds")
		assert.Contains(t, metricsText, "pathosd_check_last_result")
		assert.Contains(t, metricsText, "pathosd_check_total")
		assert.Contains(t, metricsText, "pathosd_vip_state")
		assert.Contains(t, metricsText, "pathosd_build_info")
	})

	t.Run("trigger_check_api", func(t *testing.T) {
		status, body := apiRequest(t, http.MethodPost, "/api/v1/vips/web-vip/check", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, string(body), "\"vip\":\"web-vip\"")

		status, body = apiRequest(t, http.MethodPost, "/api/v1/vips/nonexistent/check", nil)
		require.Equal(t, http.StatusNotFound, status)
		assert.Contains(t, string(body), "VIP not found")
	})
}

// kubectl runs a kubectl command and returns stdout. Fails the test on error.
func kubectl(t *testing.T, args ...string) string {
	t.Helper()
	t.Logf("kubectl %s", strings.Join(args, " "))

	cmd := exec.Command("kubectl", args...)
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "kubectl %s failed:\n%s", strings.Join(args, " "), string(out))
	return string(out)
}

// kubectlNoFail runs kubectl and returns stdout + error without failing.
func kubectlNoFail(args ...string) (string, error) {
	cmd := exec.Command("kubectl", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("kubectl %s: %w\n%s", strings.Join(args, " "), err, string(out))
	}
	return string(out), nil
}

// waitForPodReady waits until at least one pod matching the label selector is Ready.
// It polls so a scale-up that has not created its pod yet ("no matching resources")
// does not race past the wait.
func waitForPodReady(t *testing.T, namespace, labelSelector string, timeout time.Duration) {
	t.Helper()
	waitForCondition(t, fmt.Sprintf("pod ready for %s/%s", namespace, labelSelector), timeout, 500*time.Millisecond, func() bool {
		_, err := kubectlNoFail(
			"-n", namespace,
			"wait",
			"--for=condition=Ready",
			"pod",
			"-l", labelSelector,
			"--timeout=2s",
		)
		return err == nil
	})
}

// waitForCondition polls fn every interval until it returns true or timeout expires.
func waitForConditionNoFail(timeout, interval time.Duration, fn func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(interval)
	}
}

func waitForCondition(t *testing.T, description string, timeout, interval time.Duration, fn func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s after %s", description, timeout)
		}
		time.Sleep(interval)
	}
}

// scaleDeploy scales a deployment to the given replica count.
func scaleDeploy(t *testing.T, namespace, name string, replicas int) {
	t.Helper()
	kubectl(t, "-n", namespace, "scale", "deployment/"+name, "--replicas="+strconv.Itoa(replicas))
}

func startPortForward(t *testing.T, namespace, svcName string, remotePort int) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	localPort := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(
		ctx,
		"kubectl",
		"-n", namespace,
		"port-forward",
		"--address", "127.0.0.1",
		"svc/"+svcName,
		fmt.Sprintf("%d:%d", localPort, remotePort),
	)

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	require.NoError(t, cmd.Start())

	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", localPort)
	waitForCondition(t, "kubectl port-forward to become reachable", 20*time.Second, 250*time.Millisecond, func() bool {
		status, _, err := apiRequestAbsoluteNoFail(baseURL, http.MethodGet, "/healthz", nil)
		return err == nil && status == http.StatusOK
	})

	return baseURL
}

func apiRequest(t *testing.T, method, path string, body io.Reader) (int, []byte) {
	t.Helper()
	status, respBody, err := apiRequestNoFail(method, path, body)
	require.NoErrorf(t, err, "%s %s failed", method, path)
	return status, respBody
}

func apiRequestNoFail(method, path string, body io.Reader) (int, []byte, error) {
	if pathosdAPIBaseURL == "" {
		return 0, nil, fmt.Errorf("pathosd API base URL is not initialized")
	}
	return apiRequestAbsoluteNoFail(pathosdAPIBaseURL, method, path, body)
}

func apiRequestAbsoluteNoFail(baseURL, method, path string, body io.Reader) (int, []byte, error) {
	req, err := http.NewRequest(method, baseURL+path, body)
	if err != nil {
		return 0, nil, err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}

	return resp.StatusCode, respBody, nil
}

func getPathosdStatusNoFail() (DaemonStatus, error) {
	status, body, err := apiRequestNoFail(http.MethodGet, "/status", nil)
	if err != nil {
		return DaemonStatus{}, err
	}
	if status != http.StatusOK {
		return DaemonStatus{}, fmt.Errorf("/status returned HTTP %d: %s", status, string(body))
	}

	var out DaemonStatus
	if err := json.Unmarshal(body, &out); err != nil {
		return DaemonStatus{}, err
	}
	return out, nil
}

func vipStateFromStatus(status DaemonStatus, vipName string) string {
	for _, vip := range status.VIPs {
		if vip.Name == vipName {
			return vip.StateName
		}
	}
	return ""
}

func vipFromStatus(t *testing.T, status DaemonStatus, vipName string) VIPStatus {
	t.Helper()
	for _, vip := range status.VIPs {
		if vip.Name == vipName {
			return vip
		}
	}
	t.Fatalf("VIP %q not found in /status", vipName)
	return VIPStatus{}
}

func vipHealthFromStatus(status DaemonStatus, vipName string) string {
	for _, vip := range status.VIPs {
		if vip.Name == vipName {
			return vip.HealthName
		}
	}
	return ""
}

// frrShowBGP runs "vtysh -c 'show bgp ipv4 unicast json'" on the FRR pod
// and returns the raw JSON output.
func frrShowBGP(t *testing.T) string {
	t.Helper()
	return kubectl(
		t,
		"exec", "-n", e2eNamespace, "frr", "--",
		"vtysh", "-c", "show bgp ipv4 unicast json",
	)
}

func frrShowBGPPrefix(t *testing.T, prefix string) string {
	t.Helper()
	return kubectl(
		t,
		"exec", "-n", e2eNamespace, "frr", "--",
		"vtysh", "-c", fmt.Sprintf("show bgp ipv4 unicast %s json", prefix),
	)
}

// birdcNoFail runs a bird3 control command without failing the test.
func birdcNoFail(args ...string) (string, error) {
	full := append([]string{
		"exec", "-n", e2eNamespace, "bird", "--",
		"/usr/sbin/birdc", "-s", "/run/bird/bird.ctl",
	}, args...)
	return kubectlNoFail(full...)
}

// birdPeerEstablished reports whether bird3's BGP session to pathosd is
// Established (the IPv6-capable MP-BGP peer carrying IPv6 unicast).
func birdPeerEstablished() bool {
	out, err := birdcNoFail("show", "protocols", "all", "pathosd")
	if err != nil {
		return false
	}
	return strings.Contains(out, "Established")
}

func pathosdExec(t *testing.T, script string) string {
	t.Helper()
	return kubectl(
		t,
		"-n", e2eNamespace,
		"exec", "deploy/pathosd", "--",
		"/bin/sh", "-ec", script,
	)
}

func pathosdExecNoFail(script string) (string, error) {
	return kubectlNoFail(
		"-n", e2eNamespace,
		"exec", "deploy/pathosd", "--",
		"/bin/sh", "-ec", script,
	)
}

func frrRoutes(t *testing.T) map[string][]map[string]interface{} {
	t.Helper()
	routes, err := frrRoutesNoFail()
	require.NoError(t, err)
	return routes
}

func frrRoutesNoFail() (map[string][]map[string]interface{}, error) {
	raw, err := kubectlNoFail(
		"exec", "-n", e2eNamespace, "frr", "--",
		"vtysh", "-c", "show bgp ipv4 unicast json",
	)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Routes map[string][]map[string]interface{} `json:"routes"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, fmt.Errorf("unmarshal FRR JSON: %w", err)
	}
	if payload.Routes == nil {
		payload.Routes = map[string][]map[string]interface{}{}
	}

	return payload.Routes, nil
}

// podIP returns the IP of the single running, non-terminating pod matching
// the selector, waiting for the set to settle after a scale operation.
func podIP(t *testing.T, labelSelector string) string {
	t.Helper()
	var ip string
	waitForCondition(t, "one running pod for "+labelSelector, 120*time.Second, 1*time.Second, func() bool {
		raw, err := kubectlNoFail("-n", e2eNamespace, "get", "pods", "-l", labelSelector, "-o", "json")
		if err != nil {
			return false
		}
		var payload struct {
			Items []struct {
				Metadata struct {
					DeletionTimestamp *string `json:"deletionTimestamp"`
				} `json:"metadata"`
				Status struct {
					Phase string `json:"phase"`
					PodIP string `json:"podIP"`
				} `json:"status"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return false
		}
		var ips []string
		for _, p := range payload.Items {
			if p.Metadata.DeletionTimestamp == nil && p.Status.Phase == "Running" && p.Status.PodIP != "" {
				ips = append(ips, p.Status.PodIP)
			}
		}
		if len(ips) != 1 {
			return false
		}
		ip = ips[0]
		return true
	})
	return ip
}

// frrNextHops lists the next-hop IPs of every path FRR holds for prefix.
func frrNextHops(routes map[string][]map[string]interface{}, prefix string) []string {
	var hops []string
	for _, path := range routes[prefix] {
		nexthops, _ := path["nexthops"].([]interface{})
		for _, nh := range nexthops {
			m, _ := nh.(map[string]interface{})
			if ip, ok := m["ip"].(string); ok {
				hops = append(hops, ip)
			}
		}
	}
	sort.Strings(hops)
	return hops
}

// waitForFRRNextHops waits until FRR's paths for prefix have exactly the
// given next hops (nil: no route at all).
func waitForFRRNextHops(t *testing.T, description, prefix string, want []string) {
	t.Helper()
	want = append([]string(nil), want...)
	sort.Strings(want)
	var last []string
	ok := waitForConditionNoFail(90*time.Second, 2*time.Second, func() bool {
		routes, err := frrRoutesNoFail()
		if err != nil {
			return false
		}
		last = frrNextHops(routes, prefix)
		return slices.Equal(last, want)
	})
	require.Truef(t, ok, "%s: FRR next hops for %s = %v, want %v", description, prefix, last, want)
}

func frrPrefixPath(t *testing.T, prefix string) map[string]interface{} {
	t.Helper()
	path, err := frrPrefixPathNoFail(prefix)
	require.NoError(t, err)
	require.NotNilf(t, path, "route for prefix %s not found", prefix)
	return path
}

func frrPrefixPathNoFail(prefix string) (map[string]interface{}, error) {
	raw, err := kubectlNoFail(
		"exec", "-n", e2eNamespace, "frr", "--",
		"vtysh", "-c", fmt.Sprintf("show bgp ipv4 unicast %s json", prefix),
	)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Paths []map[string]interface{} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, fmt.Errorf("unmarshal FRR prefix JSON: %w", err)
	}

	path, ok := firstPathNoFail(payload.Paths)
	if !ok {
		return nil, nil
	}
	return path, nil
}

func firstRoutePath(t *testing.T, routes map[string][]map[string]interface{}, prefix string) map[string]interface{} {
	t.Helper()
	path, ok := firstRoutePathNoFail(routes, prefix)
	require.Truef(t, ok, "route for prefix %s not found", prefix)
	return path
}

func firstRoutePathNoFail(routes map[string][]map[string]interface{}, prefix string) (map[string]interface{}, bool) {
	paths, ok := routes[prefix]
	if !ok || len(paths) == 0 {
		return nil, false
	}

	return firstPathNoFail(paths)
}

func firstPathNoFail(paths []map[string]interface{}) (map[string]interface{}, bool) {
	if len(paths) == 0 {
		return nil, false
	}

	for _, p := range paths {
		switch bestpath := p["bestpath"].(type) {
		case map[string]interface{}:
			overall, ok := bestpath["overall"].(bool)
			if ok && overall {
				return p, true
			}
		case bool:
			if bestpath {
				return p, true
			}
		}
	}

	return paths[0], true
}

func extractASPath(path map[string]interface{}) string {
	if s, ok := path["path"].(string); ok && s != "" {
		return s
	}

	aspath, ok := path["aspath"].(map[string]interface{})
	if !ok {
		if s, ok := path["aspath"].(string); ok {
			return s
		}
		return ""
	}

	s, _ := aspath["string"].(string)
	return s
}

func extractCommunity(path map[string]interface{}) string {
	seen := map[string]struct{}{}

	if comm, ok := path["community"].(map[string]interface{}); ok {
		s, _ := comm["string"].(string)
		if s != "" {
			for _, m := range communityValueRE.FindAllString(s, -1) {
				seen[m] = struct{}{}
			}
		}
	}
	if comms, ok := path["communities"].(map[string]interface{}); ok {
		s, _ := comms["string"].(string)
		if s != "" {
			for _, m := range communityValueRE.FindAllString(s, -1) {
				seen[m] = struct{}{}
			}
		}
	}
	if comms, ok := path["community"].(string); ok {
		for _, m := range communityValueRE.FindAllString(comms, -1) {
			seen[m] = struct{}{}
		}
	}

	collectCommunityValues(path, false, seen)

	if len(seen) == 0 {
		return ""
	}

	values := make([]string, 0, len(seen))
	for comm := range seen {
		values = append(values, comm)
	}
	sort.Strings(values)
	return strings.Join(values, " ")
}

func collectCommunityValues(value interface{}, communityContext bool, seen map[string]struct{}) {
	switch v := value.(type) {
	case map[string]interface{}:
		for key, nested := range v {
			keyIsCommunity := communityContext || strings.Contains(strings.ToLower(key), "community")
			collectCommunityValues(nested, keyIsCommunity, seen)
		}
	case []interface{}:
		for _, nested := range v {
			collectCommunityValues(nested, communityContext, seen)
		}
	case string:
		for _, match := range communityValueRE.FindAllString(v, -1) {
			seen[match] = struct{}{}
		}
	case float64:
		if !communityContext {
			return
		}
		if v < 0 || v > float64(^uint32(0)) || math.Trunc(v) != v {
			return
		}
		n := uint32(v)
		seen[fmt.Sprintf("%d:%d", n>>16, n&0xffff)] = struct{}{}
	}
}

func countASN(asPath, asn string) int {
	count := 0
	for _, part := range strings.Fields(asPath) {
		if part == asn {
			count++
		}
	}
	return count
}

func prettyJSON(v interface{}) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("JSON marshal error: %v", err)
	}
	return string(b)
}
