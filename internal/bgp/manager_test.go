package bgp

import (
	"context"
	"fmt"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	api "github.com/osrg/gobgp/v4/api"
	"github.com/osrg/gobgp/v4/pkg/apiutil"
	bgppacket "github.com/osrg/gobgp/v4/pkg/packet/bgp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vooon/pathosd/internal/config"
	"github.com/vooon/pathosd/internal/metrics"
	"github.com/vooon/pathosd/internal/model"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type decodedPathAttrs struct {
	origin      *bgppacket.PathAttributeOrigin
	nextHop     *bgppacket.PathAttributeNextHop
	asPath      *bgppacket.PathAttributeAsPath
	communities *bgppacket.PathAttributeCommunities
}

func decodePathAttrs(t *testing.T, attrs []bgppacket.PathAttributeInterface) decodedPathAttrs {
	t.Helper()

	out := decodedPathAttrs{}
	for _, attr := range attrs {
		switch v := attr.(type) {
		case *bgppacket.PathAttributeOrigin:
			out.origin = v
		case *bgppacket.PathAttributeNextHop:
			out.nextHop = v
		case *bgppacket.PathAttributeAsPath:
			out.asPath = v
		case *bgppacket.PathAttributeCommunities:
			out.communities = v
		}
	}

	return out
}

func repeatedASN(asn uint32, n int) []uint32 {
	path := make([]uint32, n)
	for i := range path {
		path[i] = asn
	}
	return path
}

func TestBuildASPath(t *testing.T) {
	const localASN uint32 = 65000

	tests := []struct {
		name    string
		prepend int
		want    []uint32
	}{
		{
			name:    "prepend zero returns empty path",
			prepend: 0,
			want:    []uint32{},
		},
		{
			name:    "prepend one returns one ASN",
			prepend: 1,
			want:    []uint32{localASN},
		},
		{
			name:    "prepend three returns three ASNs",
			prepend: 3,
			want:    []uint32{localASN, localASN, localASN},
		},
		{
			name:    "prepend six returns six ASNs",
			prepend: 6,
			want:    repeatedASN(localASN, 6),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := buildASPath(localASN, tc.prepend)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseCommunities(t *testing.T) {
	tests := []struct {
		name    string
		in      []string
		want    []uint32
		wantErr bool
	}{
		{
			name: "single valid community",
			in:   []string{"65535:666"},
			want: []uint32{0xFFFF029A},
		},
		{
			name: "multiple valid communities",
			in:   []string{"100:200", "300:400"},
			want: []uint32{(100 << 16) | 200, (300 << 16) | 400},
		},
		{
			name:    "invalid missing colon",
			in:      []string{"bad"},
			wantErr: true,
		},
		{
			name:    "invalid high greater than uint16",
			in:      []string{"99999:1"},
			wantErr: true,
		},
		{
			name:    "invalid low greater than uint16",
			in:      []string{"1:99999"},
			wantErr: true,
		},
		{
			name: "empty slice returns empty result",
			in:   []string{},
			want: []uint32{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCommunities(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestManagerBuildPath(t *testing.T) {
	newManager := func(localAddress, localAddressIPv6 string) *Manager {
		return &Manager{
			localASN: 65000,
			cfg: &config.Config{
				Router: config.RouterConfig{
					ASN:              65000,
					RouterID:         "10.0.0.1",
					LocalAddress:     localAddress,
					LocalAddressIPv6: localAddressIPv6,
				},
			},
		}
	}

	tests := []struct {
		name            string
		manager         *Manager
		prefix          string
		prepend         int
		communities     []string
		wantErr         bool
		wantFamily      bgppacket.Family
		wantNextHop     string
		wantASPath      []uint32
		wantCommunities []uint32
	}{
		{
			name:        "valid /32 returns nlri and required attrs",
			manager:     newManager("", ""),
			prefix:      "10.1.0.1/32",
			wantNextHop: "10.0.0.1",
			wantASPath:  []uint32{},
		},
		{
			name:        "prepend adds repeated ASNs",
			manager:     newManager("", ""),
			prefix:      "10.1.0.2/32",
			prepend:     4,
			wantNextHop: "10.0.0.1",
			wantASPath:  repeatedASN(65000, 4),
		},
		{
			name:            "communities add communities attribute",
			manager:         newManager("", ""),
			prefix:          "10.1.0.3/32",
			communities:     []string{"65535:666"},
			wantNextHop:     "10.0.0.1",
			wantASPath:      []uint32{},
			wantCommunities: []uint32{0xFFFF029A},
		},
		{
			name:    "invalid prefix returns error",
			manager: newManager("", ""),
			prefix:  "not-a-prefix",
			wantErr: true,
		},
		{
			name:        "next hop uses local address when set",
			manager:     newManager("10.0.0.2", ""),
			prefix:      "10.1.0.4/32",
			wantNextHop: "10.0.0.2",
			wantASPath:  []uint32{},
		},
		{
			name:        "IPv6 /128 uses IPv6 unicast family and local_address_ipv6 next hop",
			manager:     newManager("10.0.0.2", "2001:db8::1"),
			prefix:      "2001:db8::1234/128",
			wantFamily:  bgppacket.RF_IPv6_UC,
			wantNextHop: "2001:db8::1",
			wantASPath:  []uint32{},
		},
		{
			name:    "IPv6 /128 without local_address_ipv6 returns error",
			manager: newManager("2001:db8::1", ""),
			prefix:  "2001:db8::1234/128",
			wantErr: true,
		},
		{
			name:    "IPv6 /128 with IPv4 local_address_ipv6 returns error",
			manager: newManager("10.0.0.2", "10.0.0.9"),
			prefix:  "2001:db8::1234/128",
			wantErr: true,
		},
		{
			name:        "IPv4 /32 with no local_address falls back to IPv4 router-id",
			manager:     newManager("", "2001:db8::1"),
			prefix:      "10.1.0.5/32",
			wantNextHop: "10.0.0.1",
			wantASPath:  []uint32{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path, err := tc.manager.buildPath(tc.prefix, model.RouteAttrs{ASPathPrepend: tc.prepend, Communities: tc.communities})
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, path)
			require.NotNil(t, path.Nlri)
			require.NotEmpty(t, path.Attrs)

			wantFamily := tc.wantFamily
			if wantFamily == 0 {
				wantFamily = bgppacket.RF_IPv4_UC
			}
			assert.Equal(t, wantFamily, path.Family)

			decoded := decodePathAttrs(t, path.Attrs)
			require.NotNil(t, decoded.origin)
			assert.Equal(t, bgppacket.BGP_ORIGIN_ATTR_TYPE_IGP, decoded.origin.Value)
			require.NotNil(t, decoded.nextHop)
			assert.Equal(t, tc.wantNextHop, decoded.nextHop.Value.String())
			require.NotNil(t, decoded.asPath)
			if len(tc.wantASPath) == 0 {
				assert.Empty(t, decoded.asPath.Value)
			} else {
				require.Len(t, decoded.asPath.Value, 1)
				assert.Equal(t, tc.wantASPath, decoded.asPath.Value[0].GetAS())
			}

			if len(tc.wantCommunities) > 0 {
				require.NotNil(t, decoded.communities)
				assert.Equal(t, tc.wantCommunities, decoded.communities.Value)
				return
			}
			assert.Nil(t, decoded.communities)
		})
	}

	t.Run("iBGP peers keep local AS out of AS_PATH for valid same-AS export", func(t *testing.T) {
		manager := &Manager{
			localASN: 65000,
			cfg: &config.Config{
				Router: config.RouterConfig{
					ASN:      65000,
					RouterID: "10.0.0.1",
				},
				BGP: config.BGPConfig{
					Neighbors: []config.NeighborConfig{
						{Name: "ibgp-peer", Address: "10.0.0.2", PeerASN: 65000, Port: 179},
					},
				},
			},
		}

		path, err := manager.buildPath("10.1.0.99/32", model.RouteAttrs{ASPathPrepend: 4, Communities: []string{"65535:666"}})
		require.NoError(t, err)
		decoded := decodePathAttrs(t, path.Attrs)
		require.NotNil(t, decoded.asPath)
		assert.Empty(t, decoded.asPath.Value)
		require.NotNil(t, decoded.communities)
		assert.Equal(t, []uint32{0xFFFF029A}, decoded.communities.Value)
	})
}

func TestManagerBuildGlobalConfig(t *testing.T) {
	t.Run("uses configured listen address and port", func(t *testing.T) {
		m := &Manager{
			cfg: &config.Config{
				Router: config.RouterConfig{
					ASN:      65000,
					RouterID: "10.0.0.1",
				},
				BGP: config.BGPConfig{
					ListenAddress: "127.0.0.1",
					ListenPort:    1179,
				},
			},
		}

		global := m.buildGlobalConfig()
		assert.Equal(t, int32(1179), global.ListenPort)
		assert.Equal(t, []string{"127.0.0.1"}, global.ListenAddresses)
	})

	t.Run("falls back to router.local_address and default listen port", func(t *testing.T) {
		m := &Manager{
			cfg: &config.Config{
				Router: config.RouterConfig{
					ASN:          65000,
					RouterID:     "10.0.0.1",
					LocalAddress: "127.0.0.2",
				},
			},
		}

		global := m.buildGlobalConfig()
		assert.Equal(t, int32(179), global.ListenPort)
		assert.Equal(t, []string{"127.0.0.2"}, global.ListenAddresses)
	})

	t.Run("falls back to wildcard listen address when no local_address", func(t *testing.T) {
		m := &Manager{
			cfg: &config.Config{
				Router: config.RouterConfig{
					ASN:      65000,
					RouterID: "10.0.0.1",
				},
			},
		}

		global := m.buildGlobalConfig()
		assert.Equal(t, []string{"0.0.0.0"}, global.ListenAddresses)
	})

	t.Run("IPv6 VIPs do not auto-append an IPv6 listen address", func(t *testing.T) {
		m := &Manager{
			cfg: &config.Config{
				Router: config.RouterConfig{
					ASN:              65000,
					RouterID:         "10.0.0.1",
					LocalAddress:     "127.0.0.2",
					LocalAddressIPv6: "2001:db8::1",
				},
				VIPs: []config.VIPConfig{{Name: "v6", Prefix: "2001:db8::2/128"}},
			},
		}

		global := m.buildGlobalConfig()
		assert.Equal(t, []string{"127.0.0.2"}, global.ListenAddresses)
	})
}

func TestManagerBuildPeer(t *testing.T) {
	newManager := func(routerLocalAddress string) *Manager {
		graceful := true
		return &Manager{
			cfg: &config.Config{
				Router: config.RouterConfig{
					ASN:          65000,
					RouterID:     "10.0.0.1",
					LocalAddress: routerLocalAddress,
				},
				BGP: config.BGPConfig{
					GracefulRestart: &graceful,
				},
			},
		}
	}

	t.Run("auth_password is passed through as TCP MD5 key", func(t *testing.T) {
		m := newManager("127.0.0.1")
		peer, err := m.buildPeer(config.NeighborConfig{
			Name: "frr", Address: "127.0.0.2", PeerASN: 65002, Port: 179,
			AuthPassword: "s3cret",
		})
		require.NoError(t, err)
		assert.Equal(t, "s3cret", peer.Conf.AuthPassword)

		peer, err = m.buildPeer(config.NeighborConfig{Name: "frr", Address: "127.0.0.2", PeerASN: 65002, Port: 179})
		require.NoError(t, err)
		assert.Empty(t, peer.Conf.AuthPassword)
	})

	t.Run("passive peer keeps passive mode and local bind fallback", func(t *testing.T) {
		m := newManager("127.0.0.1")
		peer, err := m.buildPeer(config.NeighborConfig{
			Name:    "frr",
			Address: "127.0.0.2",
			PeerASN: 65002,
			Port:    179,
			Passive: true,
		})
		require.NoError(t, err)
		require.NotNil(t, peer.Transport)
		assert.True(t, peer.Transport.PassiveMode)
		assert.Equal(t, "127.0.0.1", peer.Transport.LocalAddress)
		assert.Equal(t, uint32(179), peer.Transport.RemotePort)
	})

	t.Run("active peer uses neighbor local_address override", func(t *testing.T) {
		m := newManager("127.0.0.1")
		peer, err := m.buildPeer(config.NeighborConfig{
			Name:         "frr",
			Address:      "127.0.0.2",
			PeerASN:      65002,
			Port:         179,
			LocalAddress: "127.0.0.3",
		})
		require.NoError(t, err)
		require.NotNil(t, peer.Transport)
		assert.False(t, peer.Transport.PassiveMode)
		assert.Equal(t, "127.0.0.3", peer.Transport.LocalAddress)
		assert.Equal(t, uint32(179), peer.Transport.RemotePort)
	})

	t.Run("active localhost self-endpoint is rejected", func(t *testing.T) {
		m := newManager("127.0.0.2")
		_, err := m.buildPeer(config.NeighborConfig{
			Name:    "loop",
			Address: "127.0.0.2",
			PeerASN: 65002,
			Port:    179,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must differ from neighbor address")
	})

	t.Run("multihop enabled without explicit TTL sets Enabled=true MultihopTtl=0", func(t *testing.T) {
		m := newManager("10.0.0.1")
		peer, err := m.buildPeer(config.NeighborConfig{
			Name:           "spine",
			Address:        "10.0.0.2",
			PeerASN:        65100,
			Port:           179,
			EnableMultihop: true,
		})
		require.NoError(t, err)
		require.NotNil(t, peer.EbgpMultihop)
		assert.True(t, peer.EbgpMultihop.Enabled)
		assert.Equal(t, uint32(0), peer.EbgpMultihop.MultihopTtl)
	})

	t.Run("multihop enabled with explicit TTL propagates TTL", func(t *testing.T) {
		m := newManager("10.0.0.1")
		peer, err := m.buildPeer(config.NeighborConfig{
			Name:           "spine",
			Address:        "10.0.0.2",
			PeerASN:        65100,
			Port:           179,
			EnableMultihop: true,
			MultihopTTL:    5,
		})
		require.NoError(t, err)
		require.NotNil(t, peer.EbgpMultihop)
		assert.True(t, peer.EbgpMultihop.Enabled)
		assert.Equal(t, uint32(5), peer.EbgpMultihop.MultihopTtl)
	})

	t.Run("multihop disabled leaves EbgpMultihop nil", func(t *testing.T) {
		m := newManager("10.0.0.1")
		peer, err := m.buildPeer(config.NeighborConfig{
			Name:    "leaf",
			Address: "10.0.0.2",
			PeerASN: 65100,
			Port:    179,
		})
		require.NoError(t, err)
		assert.Nil(t, peer.EbgpMultihop)
	})

	afSafiFamilies := func(peer *api.Peer) []api.Family_Afi {
		var out []api.Family_Afi
		for _, af := range peer.AfiSafis {
			if af.Config != nil && af.Config.Family != nil {
				out = append(out, af.Config.Family.Afi)
			}
		}
		return out
	}

	t.Run("IPv6 unicast AfiSafi enabled only when an IPv6 VIP is configured", func(t *testing.T) {
		m := newManager("2001:db8::1")
		m.cfg.VIPs = []config.VIPConfig{
			{Name: "v6", Prefix: "2001:db8::2/128"},
		}
		peer, err := m.buildPeer(config.NeighborConfig{Name: "bird", Address: "2001:db8::3", PeerASN: 65300, Port: 179})
		require.NoError(t, err)
		assert.ElementsMatch(t, []api.Family_Afi{api.Family_AFI_IP, api.Family_AFI_IP6}, afSafiFamilies(peer))
	})

	t.Run("only IPv4 unicast AfiSafi when no IPv6 VIP is configured", func(t *testing.T) {
		m := newManager("127.0.0.1")
		peer, err := m.buildPeer(config.NeighborConfig{Name: "frr", Address: "127.0.0.2", PeerASN: 65300, Port: 179})
		require.NoError(t, err)
		assert.ElementsMatch(t, []api.Family_Afi{api.Family_AFI_IP}, afSafiFamilies(peer))
	})

	// The families are fixed when the session opens, but VIPs can be added
	// by reload: local_address_ipv6 (restart-only) must be enough to get
	// IPv6 unicast, or the first IPv6 VIP added later is never exported.
	t.Run("IPv6 unicast AfiSafi enabled by local_address_ipv6 without an IPv6 VIP", func(t *testing.T) {
		m := newManager("127.0.0.1")
		m.cfg.Router.LocalAddressIPv6 = "2001:db8::1"
		m.cfg.VIPs = []config.VIPConfig{{Name: "v4", Prefix: "10.0.0.9/32"}}
		peer, err := m.buildPeer(config.NeighborConfig{Name: "frr", Address: "127.0.0.2", PeerASN: 65300, Port: 179})
		require.NoError(t, err)
		assert.ElementsMatch(t, []api.Family_Afi{api.Family_AFI_IP, api.Family_AFI_IP6}, afSafiFamilies(peer))
	})
}

func startTestBGPServer(t *testing.T) *Manager {
	t.Helper()

	cfg := &config.Config{
		Router: config.RouterConfig{
			ASN:      65000,
			RouterID: "10.0.0.1",
		},
		BGP: config.BGPConfig{
			ListenPort: 1179,
			Neighbors:  []config.NeighborConfig{},
		},
	}

	m := NewManager(cfg, nil)
	require.NoError(t, m.Start(context.Background()))
	t.Cleanup(func() { m.Stop(context.Background()) })
	return m
}

func TestManagerIntegrationWithLocalGoBGP(t *testing.T) {
	m := startTestBGPServer(t)

	t.Run("start succeeds with valid config", func(t *testing.T) {
		require.NotNil(t, m.Server())
	})

	t.Run("announce VIP succeeds", func(t *testing.T) {
		require.NoError(t, m.AnnounceVIP(context.Background(), "10.1.0.1/32", model.RouteAttrs{}))
	})

	t.Run("withdraw VIP succeeds", func(t *testing.T) {
		require.NoError(t, m.WithdrawVIP(context.Background(), "10.1.0.1/32"))
	})

	t.Run("pessimize VIP succeeds", func(t *testing.T) {
		require.NoError(t, m.PessimizeVIP(context.Background(), "10.1.0.1/32", model.RouteAttrs{ASPathPrepend: 3, Communities: []string{"65535:666"}}))
	})

	t.Run("peer states empty without configured peers", func(t *testing.T) {
		peers := m.GetPeerStates(context.Background())
		assert.Empty(t, peers)
	})

	t.Run("announce invalid prefix returns error", func(t *testing.T) {
		err := m.AnnounceVIP(context.Background(), "invalid-prefix", model.RouteAttrs{})
		require.Error(t, err)
	})
}

func TestManagerIntegrationGoBGPAPIEnabled(t *testing.T) {
	bgpPort := reserveTCPPort(t)
	apiPort := reserveTCPPort(t)
	apiListen := fmt.Sprintf("127.0.0.1:%d", apiPort)

	cfg := &config.Config{
		Router: config.RouterConfig{
			ASN:      65000,
			RouterID: "10.0.0.1",
		},
		BGP: config.BGPConfig{
			ListenPort: bgpPort,
			GoBGPAPI: config.GoBGPAPIConfig{
				Enabled: true,
				Listen:  apiListen,
			},
			Neighbors: []config.NeighborConfig{},
		},
	}

	m := NewManager(cfg, nil)
	require.NoError(t, m.Start(context.Background()))
	t.Cleanup(func() { m.Stop(context.Background()) })

	require.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp", apiListen, 200*time.Millisecond)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}, 5*time.Second, 100*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	conn, err := grpc.NewClient(apiListen, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	client := api.NewGoBgpServiceClient(conn)
	stream, err := client.ListPeer(ctx, &api.ListPeerRequest{})
	require.NoError(t, err)

	_, err = stream.Recv()
	require.ErrorIs(t, err, io.EOF)
}

func reserveTCPPort(t *testing.T) int {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}

func waitForPeerEstablished(t *testing.T, m *Manager, addr string) {
	t.Helper()

	require.Eventually(t, func() bool {
		for _, peer := range m.GetPeerStates(context.Background()) {
			if peer.Address == addr && peer.SessionState == "established" {
				return true
			}
		}
		return false
	}, 8*time.Second, 100*time.Millisecond)
}

func listAdjOutPaths(t *testing.T, m *Manager, peerAddr, prefix string) []*apiutil.Path {
	t.Helper()

	var out []*apiutil.Path
	err := m.Server().ListPath(apiutil.ListPathRequest{
		TableType: api.TableType_TABLE_TYPE_ADJ_OUT,
		Name:      peerAddr,
		Family:    bgppacket.RF_IPv4_UC,
		Prefixes: []*apiutil.LookupPrefix{{
			Prefix:       prefix,
			LookupOption: apiutil.LOOKUP_EXACT,
		}},
	}, func(_ bgppacket.NLRI, paths []*apiutil.Path) {
		out = append(out, paths...)
	})
	require.NoError(t, err)
	return out
}

func hasCommunity(path *apiutil.Path, community uint32) bool {
	for _, attr := range path.Attrs {
		commAttr, ok := attr.(*bgppacket.PathAttributeCommunities)
		if !ok {
			continue
		}
		if slices.Contains(commAttr.Value, community) {
			return true
		}
	}
	return false
}

func routeStateSamples(t *testing.T, m *metrics.Metrics, prefix, peerIP string) []float64 {
	t.Helper()

	mfs, err := m.Registry.Gather()
	require.NoError(t, err)

	var values []float64
	for _, mf := range mfs {
		if mf.GetName() != "pathosd_route_state" {
			continue
		}
		for _, metric := range mf.GetMetric() {
			var nlri, peer string
			for _, label := range metric.GetLabel() {
				switch label.GetName() {
				case "nlri":
					nlri = label.GetValue()
				case "peer_ip":
					peer = label.GetValue()
				}
			}
			if nlri == prefix && peer == peerIP {
				values = append(values, metric.GetGauge().GetValue())
			}
		}
	}
	return values
}

func TestManagerIntegrationIBGPTransitionsProduceAdjOutAndRouteStateMetrics(t *testing.T) {
	senderPort := reserveTCPPort(t)
	receiverPort := reserveTCPPort(t)

	receiverCfg := &config.Config{
		Router: config.RouterConfig{
			ASN:      65000,
			RouterID: "127.0.0.2",
		},
		BGP: config.BGPConfig{
			ListenPort: receiverPort,
			Neighbors: []config.NeighborConfig{
				{
					Name:    "sender",
					Address: "127.0.0.1",
					PeerASN: 65000,
					Port:    uint16(senderPort),
					Passive: true,
				},
			},
		},
	}
	senderCfg := &config.Config{
		Router: config.RouterConfig{
			ASN:      65000,
			RouterID: "127.0.0.1",
		},
		BGP: config.BGPConfig{
			ListenPort: senderPort,
			Neighbors: []config.NeighborConfig{
				{
					Name:    "receiver",
					Address: "127.0.0.1",
					PeerASN: 65000,
					Port:    uint16(receiverPort),
				},
			},
		},
	}

	senderMetrics := metrics.New([]float64{0.1})

	receiver := NewManager(receiverCfg, nil)
	require.NoError(t, receiver.Start(context.Background()))
	t.Cleanup(func() { receiver.Stop(context.Background()) })
	require.NoError(t, receiver.AddPeers(context.Background()))

	sender := NewManager(senderCfg, senderMetrics)
	require.NoError(t, sender.Start(context.Background()))
	t.Cleanup(func() { sender.Stop(context.Background()) })
	require.NoError(t, sender.AddPeers(context.Background()))

	waitForPeerEstablished(t, sender, "127.0.0.1")
	waitForPeerEstablished(t, receiver, "127.0.0.1")

	const prefix = "10.1.0.50/32"
	require.NoError(t, sender.AnnounceVIP(context.Background(), prefix, model.RouteAttrs{}))

	var announced []*apiutil.Path
	require.Eventually(t, func() bool {
		announced = listAdjOutPaths(t, sender, "127.0.0.1", prefix)
		return len(announced) > 0
	}, 8*time.Second, 100*time.Millisecond)

	announceAttrs := decodePathAttrs(t, announced[0].Attrs)
	require.NotNil(t, announceAttrs.asPath)
	assert.Empty(t, announceAttrs.asPath.Value)

	require.Eventually(t, func() bool {
		samples := routeStateSamples(t, senderMetrics, prefix, "127.0.0.1")
		return slices.Contains(samples, 1)
	}, 8*time.Second, 100*time.Millisecond)

	require.NoError(t, sender.PessimizeVIP(context.Background(), prefix, model.RouteAttrs{ASPathPrepend: 3, Communities: []string{"65535:666"}}))

	require.Eventually(t, func() bool {
		paths := listAdjOutPaths(t, sender, "127.0.0.1", prefix)
		for _, p := range paths {
			if hasCommunity(p, 0xFFFF029A) {
				decoded := decodePathAttrs(t, p.Attrs)
				return decoded.asPath != nil && len(decoded.asPath.Value) == 0
			}
		}
		return false
	}, 8*time.Second, 100*time.Millisecond)

	require.NoError(t, sender.AnnounceVIP(context.Background(), prefix, model.RouteAttrs{}))

	require.Eventually(t, func() bool {
		paths := listAdjOutPaths(t, sender, "127.0.0.1", prefix)
		if len(paths) == 0 {
			return false
		}
		for _, p := range paths {
			if hasCommunity(p, 0xFFFF029A) {
				return false
			}
		}
		return true
	}, 8*time.Second, 100*time.Millisecond)

	require.NoError(t, sender.WithdrawVIP(context.Background(), prefix))
	require.Eventually(t, func() bool {
		return len(listAdjOutPaths(t, sender, "127.0.0.1", prefix)) == 0
	}, 8*time.Second, 100*time.Millisecond)

	require.Eventually(t, func() bool {
		samples := routeStateSamples(t, senderMetrics, prefix, "127.0.0.1")
		return slices.Contains(samples, 0)
	}, 8*time.Second, 100*time.Millisecond)
}

// md5PeerPair starts a passive receiver and an active sender on loopback with
// the given TCP MD5 passwords and returns both managers.
func md5PeerPair(t *testing.T, senderPassword, receiverPassword string) (sender, receiver *Manager) {
	t.Helper()
	senderPort := reserveTCPPort(t)
	receiverPort := reserveTCPPort(t)

	receiverCfg := &config.Config{
		Router: config.RouterConfig{ASN: 65000, RouterID: "127.0.0.2"},
		BGP: config.BGPConfig{
			ListenPort: receiverPort,
			Neighbors: []config.NeighborConfig{{
				Name: "sender", Address: "127.0.0.1", PeerASN: 65000,
				Port: uint16(senderPort), Passive: true, AuthPassword: receiverPassword,
			}},
		},
	}
	senderCfg := &config.Config{
		Router: config.RouterConfig{ASN: 65000, RouterID: "127.0.0.1"},
		BGP: config.BGPConfig{
			ListenPort: senderPort,
			Neighbors: []config.NeighborConfig{{
				Name: "receiver", Address: "127.0.0.1", PeerASN: 65000,
				Port: uint16(receiverPort), AuthPassword: senderPassword,
			}},
		},
	}

	receiver = NewManager(receiverCfg, nil)
	require.NoError(t, receiver.Start(context.Background()))
	t.Cleanup(func() { receiver.Stop(context.Background()) })
	require.NoError(t, receiver.AddPeers(context.Background()))

	sender = NewManager(senderCfg, nil)
	require.NoError(t, sender.Start(context.Background()))
	t.Cleanup(func() { sender.Stop(context.Background()) })
	require.NoError(t, sender.AddPeers(context.Background()))
	return sender, receiver
}

func peerEstablished(m *Manager, addr string) bool {
	for _, peer := range m.GetPeerStates(context.Background()) {
		if peer.Address == addr && peer.SessionState == "established" {
			return true
		}
	}
	return false
}

// TestManagerIntegrationTCPMD5 exercises TCP_MD5SIG end to end on loopback:
// matching keys establish, a mismatch never does (the kernel drops unsigned
// or wrongly signed segments, so the session cannot even complete the TCP
// handshake).
func TestManagerIntegrationTCPMD5(t *testing.T) {
	t.Run("matching passwords establish", func(t *testing.T) {
		sender, receiver := md5PeerPair(t, "pathosd-md5-test", "pathosd-md5-test")
		waitForPeerEstablished(t, sender, "127.0.0.1")
		waitForPeerEstablished(t, receiver, "127.0.0.1")
	})

	t.Run("mismatched passwords never establish", func(t *testing.T) {
		sender, receiver := md5PeerPair(t, "pathosd-md5-test", "something-else")
		require.Never(t, func() bool {
			return peerEstablished(sender, "127.0.0.1") || peerEstablished(receiver, "127.0.0.1")
		}, 3*time.Second, 200*time.Millisecond)
	})
}

func listGlobalPaths(t *testing.T, m *Manager, prefix string) []*apiutil.Path {
	t.Helper()

	var out []*apiutil.Path
	err := m.Server().ListPath(apiutil.ListPathRequest{
		TableType: api.TableType_TABLE_TYPE_GLOBAL,
		Family:    bgppacket.RF_IPv4_UC,
		Prefixes: []*apiutil.LookupPrefix{{
			Prefix:       prefix,
			LookupOption: apiutil.LOOKUP_EXACT,
		}},
	}, func(_ bgppacket.NLRI, paths []*apiutil.Path) {
		out = append(out, paths...)
	})
	require.NoError(t, err)
	return out
}

// Three speakers in three ASNs: left -- middle -- right. A route originated
// by left must not enter middle's RIB nor be re-advertised to right, while
// middle's own VIP reaches both. Also covers the withdrawn-VIP case: middle
// must not pass on left's path for a prefix it does not announce itself.
func TestManagerIntegrationReceivedRoutesAreNotImportedOrReadvertised(t *testing.T) {
	leftPort, middlePort, rightPort := reserveTCPPort(t), reserveTCPPort(t), reserveTCPPort(t)

	// All three share 127.0.0.1, so each session is told apart by port and
	// the peers of middle are passive on distinct loopback addresses.
	start := func(asn uint32, routerID string, port int, listen string, neighbors ...config.NeighborConfig) *Manager {
		m := NewManager(&config.Config{
			Router: config.RouterConfig{ASN: asn, RouterID: routerID, LocalAddress: listen},
			BGP:    config.BGPConfig{ListenPort: port, Neighbors: neighbors},
		}, nil)
		require.NoError(t, m.Start(context.Background()))
		t.Cleanup(func() { m.Stop(context.Background()) })
		require.NoError(t, m.AddPeers(context.Background()))
		return m
	}
	left := start(65001, "127.0.0.11", leftPort, "127.0.0.11",
		config.NeighborConfig{Name: "middle", Address: "127.0.0.12", PeerASN: 65002, Port: uint16(middlePort)})
	right := start(65003, "127.0.0.13", rightPort, "127.0.0.13",
		config.NeighborConfig{Name: "middle", Address: "127.0.0.12", PeerASN: 65002, Port: uint16(middlePort)})
	middle := start(65002, "127.0.0.12", middlePort, "127.0.0.12",
		config.NeighborConfig{Name: "left", Address: "127.0.0.11", PeerASN: 65001, Port: uint16(leftPort), Passive: true},
		config.NeighborConfig{Name: "right", Address: "127.0.0.13", PeerASN: 65003, Port: uint16(rightPort), Passive: true})

	waitForPeerEstablished(t, middle, "127.0.0.11")
	waitForPeerEstablished(t, middle, "127.0.0.13")

	const foreign, own = "10.9.0.1/32", "10.9.0.2/32"
	require.NoError(t, left.AnnounceVIP(context.Background(), foreign, model.RouteAttrs{}))
	require.NoError(t, middle.AnnounceVIP(context.Background(), own, model.RouteAttrs{}))

	// Poll on the test goroutine: testify's Eventually and Never run the
	// condition on their own goroutine, which can still be inside ListPath
	// when the test returns and the servers stop.
	waitUntil := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	waitUntil("middle to originate its own VIP to both peers", func() bool {
		return len(listAdjOutPaths(t, middle, "127.0.0.11", own)) > 0 && len(listAdjOutPaths(t, middle, "127.0.0.13", own)) > 0
	})
	waitUntil("left to send its route to middle", func() bool {
		return len(listAdjOutPaths(t, left, "127.0.0.12", foreign)) > 0
	})

	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		require.Empty(t, listGlobalPaths(t, middle, foreign), "a received route must not be imported")
		require.Empty(t, listAdjOutPaths(t, middle, "127.0.0.13", foreign), "a received route must not be re-advertised")
	}
	assert.Empty(t, listGlobalPaths(t, right, own), "right is a pathosd speaker too and imports nothing")
}
