package bgp

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	api "github.com/osrg/gobgp/v4/api"
	"github.com/osrg/gobgp/v4/pkg/apiutil"
	gobgpmetrics "github.com/osrg/gobgp/v4/pkg/metrics"
	bgppacket "github.com/osrg/gobgp/v4/pkg/packet/bgp"
	"github.com/osrg/gobgp/v4/pkg/server"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/vooon/pathosd/internal/config"
	pathosmetrics "github.com/vooon/pathosd/internal/metrics"
	"github.com/vooon/pathosd/internal/model"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type Manager struct {
	server              *server.BgpServer
	cfg                 *config.Config
	localASN            uint32
	fsmTimingsCollector gobgpmetrics.FSMTimingsCollector
	mu                  sync.Mutex
	installedRouteUUID  map[string]uuid.UUID
	metrics             *pathosmetrics.Metrics
	routeStateByPrefix  map[string]map[string]routeStateLabels
	tracer              trace.Tracer
	logLevel            *slog.LevelVar
}

// SetLogLevel changes the level of the embedded GoBGP logger (config reload
// of logging.level).
func (m *Manager) SetLogLevel(level string) {
	m.logLevel.Set(goBGPLevelFromString(level))
}

func NewManager(cfg *config.Config, metrics *pathosmetrics.Metrics) *Manager {
	gobgpLog := slog.New(newGoBGPHandler(slog.Default().Handler())).With("component", "gobgp")
	fsmTimingsCollector := gobgpmetrics.NewFSMTimingsCollector()
	logLevel := newGoBGPLevelVar(cfg.Logging.Level)
	serverOptions := []server.ServerOption{
		server.LoggerOption(gobgpLog, logLevel),
		server.TimingHookOption(fsmTimingsCollector),
	}

	if cfg.BGP.GoBGPAPI.Enabled {
		listenAddress := cfg.BGP.GoBGPAPI.Listen
		if listenAddress == "" {
			listenAddress = config.DefaultGoBGPAPIListen
		}
		serverOptions = append(serverOptions, server.GrpcListenAddress(listenAddress))
		slog.Info("GoBGP gRPC API enabled", "listen", listenAddress)
	}

	s := server.NewBgpServer(serverOptions...)
	return &Manager{
		server:              s,
		cfg:                 cfg,
		localASN:            cfg.Router.ASN,
		fsmTimingsCollector: fsmTimingsCollector,
		metrics:             metrics,
		installedRouteUUID:  make(map[string]uuid.UUID),
		routeStateByPrefix:  make(map[string]map[string]routeStateLabels),
		tracer:              otel.Tracer("pathosd/bgp"),
		logLevel:            logLevel,
	}
}

func (m *Manager) RegisterMetrics(reg prometheus.Registerer) error {
	collectors := []prometheus.Collector{
		gobgpmetrics.NewBgpCollector(m.server),
		m.fsmTimingsCollector,
	}
	for _, collector := range collectors {
		if err := reg.Register(collector); err != nil {
			if _, ok := err.(prometheus.AlreadyRegisteredError); ok {
				continue
			}
			return fmt.Errorf("registering GoBGP collector: %w", err)
		}
	}
	return nil
}

func (m *Manager) Start(ctx context.Context) error {
	go m.server.Serve()

	req := &api.StartBgpRequest{
		Global: m.buildGlobalConfig(),
	}
	if err := m.server.StartBgp(ctx, req); err != nil {
		return fmt.Errorf("starting BGP: %w", err)
	}
	if err := m.rejectReceivedRoutes(ctx); err != nil {
		return err
	}
	slog.Info("BGP server started", "asn", m.cfg.Router.ASN, "router_id", m.cfg.Router.RouterID)
	return nil
}

// localOnlyPolicy is the name of the import policy that accepts locally
// originated paths.
const localOnlyPolicy = "pathosd-local-only"

// rejectReceivedRoutes installs a global import policy that accepts only
// locally originated paths and rejects everything else. pathosd originates
// its own VIPs and never needs a route from a peer; with GoBGP's default
// (accept) a received route would enter the RIB and be re-advertised to the
// other peers, including a VIP prefix this node has just withdrawn. A plain
// default-reject would not do: GoBGP runs local paths through the same
// import policy.
func (m *Manager) rejectReceivedRoutes(ctx context.Context) error {
	policy := &api.Policy{
		Name: localOnlyPolicy,
		Statements: []*api.Statement{{
			Name:       localOnlyPolicy,
			Conditions: &api.Conditions{RouteType: api.Conditions_ROUTE_TYPE_LOCAL},
			Actions:    &api.Actions{RouteAction: api.RouteAction_ROUTE_ACTION_ACCEPT},
		}},
	}
	if err := m.server.AddPolicy(ctx, &api.AddPolicyRequest{Policy: policy}); err != nil {
		return fmt.Errorf("adding BGP import policy: %w", err)
	}
	err := m.server.SetPolicyAssignment(ctx, &api.SetPolicyAssignmentRequest{
		Assignment: &api.PolicyAssignment{
			Name:          "global",
			Direction:     api.PolicyDirection_POLICY_DIRECTION_IMPORT,
			Policies:      []*api.Policy{{Name: localOnlyPolicy}},
			DefaultAction: api.RouteAction_ROUTE_ACTION_REJECT,
		},
	})
	if err != nil {
		return fmt.Errorf("assigning BGP import policy: %w", err)
	}
	return nil
}

func (m *Manager) AddPeers(ctx context.Context) error {
	for _, n := range m.cfg.BGP.Neighbors {
		peer, err := m.buildPeer(n)
		if err != nil {
			return fmt.Errorf("building peer %s (%s): %w", n.Name, n.Address, err)
		}

		if err := m.server.AddPeer(ctx, &api.AddPeerRequest{Peer: peer}); err != nil {
			return fmt.Errorf("adding peer %s (%s): %w", n.Name, n.Address, err)
		}
		slog.Info("BGP peer added", "name", n.Name, "address", n.Address, "peer_asn", n.PeerASN, "tcp_md5", n.AuthPassword != "")
	}
	return nil
}

func (m *Manager) buildGlobalConfig() *api.Global {
	listenPort := m.cfg.BGP.ListenPort
	if listenPort == 0 {
		listenPort = 179
	}

	return &api.Global{
		Asn:             m.cfg.Router.ASN,
		RouterId:        m.cfg.Router.RouterID,
		ListenPort:      int32(listenPort),
		ListenAddresses: []string{m.effectiveListenAddress()},
	}
}

func (m *Manager) effectiveListenAddress() string {
	if m.cfg.BGP.ListenAddress != "" {
		return m.cfg.BGP.ListenAddress
	}
	if m.cfg.Router.LocalAddress != "" {
		return m.cfg.Router.LocalAddress
	}
	return "0.0.0.0"
}

func (m *Manager) peerLocalAddress(n config.NeighborConfig) string {
	if n.LocalAddress != "" {
		return n.LocalAddress
	}
	return m.cfg.Router.LocalAddress
}

func (m *Manager) buildPeer(n config.NeighborConfig) (*api.Peer, error) {
	localAddress := m.peerLocalAddress(n)
	if !n.Passive && localAddress != "" && localAddress == n.Address {
		return nil, fmt.Errorf(
			"active peer local_address %q must differ from neighbor address %q to avoid self-dial",
			localAddress,
			n.Address,
		)
	}

	peer := &api.Peer{
		Conf: &api.PeerConf{
			NeighborAddress: n.Address,
			PeerAsn:         n.PeerASN,
			Description:     n.Name,
			// TCP MD5: GoBGP sets TCP_MD5SIG on the listener and on the
			// outgoing socket for this peer address.
			AuthPassword: n.AuthPassword,
		},
		Transport: &api.Transport{
			LocalAddress: localAddress,
			RemotePort:   uint32(n.Port),
		},
		AfiSafis: m.buildPeerAfiSafis(),
	}

	if n.Passive {
		peer.Transport.PassiveMode = true
	}

	if m.cfg.BGP.GracefulRestart != nil && *m.cfg.BGP.GracefulRestart {
		peer.GracefulRestart = &api.GracefulRestart{Enabled: true}
	}

	if m.cfg.BGP.HoldTime != nil {
		peer.Timers = &api.Timers{
			Config: &api.TimersConfig{
				HoldTime: uint64(m.cfg.BGP.HoldTime.Seconds()),
			},
		}
		if m.cfg.BGP.KeepaliveTime != nil {
			peer.Timers.Config.KeepaliveInterval = uint64(m.cfg.BGP.KeepaliveTime.Seconds())
		}
	}

	if n.EnableMultihop {
		peer.EbgpMultihop = &api.EbgpMultihop{
			Enabled:     true,
			MultihopTtl: n.MultihopTTL,
		}
	}

	if n.BFD != nil && n.BFD.Enabled {
		peer.Bfd = &api.BfdPeerConfig{
			Enabled:                  true,
			Port:                     n.BFD.Port,
			DesiredMinimumTxInterval: n.BFD.DesiredMinimumTxInterval,
			RequiredMinimumReceive:   n.BFD.RequiredMinimumReceive,
			DetectionMultiplier:      n.BFD.DetectionMultiplier,
		}
	}

	return peer, nil
}

// AnnounceVIP installs (or replaces) the VIP route at full priority with the
// given attributes.
func (m *Manager) AnnounceVIP(ctx context.Context, prefix string, attrs model.RouteAttrs) error {
	return m.originate(ctx, prefix, attrs, "announce")
}

// PessimizeVIP installs (or replaces) the VIP route with lowered priority
// attributes. It is the same operation as AnnounceVIP; the distinct name keeps
// traces and logs readable.
func (m *Manager) PessimizeVIP(ctx context.Context, prefix string, attrs model.RouteAttrs) error {
	return m.originate(ctx, prefix, attrs, "pessimize")
}

func (m *Manager) originate(ctx context.Context, prefix string, attrs model.RouteAttrs, operation string) error {
	_, span := m.tracer.Start(ctx, "bgp."+operation,
		trace.WithAttributes(
			attribute.String("bgp.prefix", prefix),
			attribute.String("bgp.operation", operation),
			attribute.Int("bgp.prepend", attrs.ASPathPrepend),
			attribute.StringSlice("bgp.communities", attrs.Communities),
		),
		trace.WithSpanKind(trace.SpanKindInternal),
	)
	defer span.End()
	err := m.upsertVIP(prefix, attrs, operation)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

func (m *Manager) WithdrawVIP(ctx context.Context, prefix string) error {
	_, span := m.tracer.Start(ctx, "bgp.withdraw",
		trace.WithAttributes(
			attribute.String("bgp.prefix", prefix),
			attribute.String("bgp.operation", "withdraw"),
		),
		trace.WithSpanKind(trace.SpanKindInternal),
	)
	defer span.End()

	path, err := m.buildPath(prefix, model.RouteAttrs{})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	oldUUID, ok := m.installedUUID(prefix)

	if ok {
		err = m.server.DeletePath(apiutil.DeletePathRequest{
			UUIDs: []uuid.UUID{oldUUID},
		})
	} else {
		err = m.server.DeletePath(apiutil.DeletePathRequest{
			Paths: []*apiutil.Path{path},
		})
	}
	if err != nil {
		operr := m.pathOpError("withdraw", prefix, err)
		span.RecordError(operr)
		span.SetStatus(codes.Error, operr.Error())
		return operr
	}

	m.clearInstalledUUID(prefix)
	m.syncRouteStateMetric(context.Background(), prefix)
	slog.Info("BGP withdraw", "prefix", prefix)
	return nil
}

func (m *Manager) upsertVIP(prefix string, attrs model.RouteAttrs, operation string) error {
	if attrs.ASPathPrepend > 0 && m.hasIBGPPeer() {
		slog.Warn(
			"ignoring local ASN prepend for iBGP-originated route",
			"operation", operation,
			"prefix", prefix,
			"prepend", attrs.ASPathPrepend,
		)
	}

	path, err := m.buildPath(prefix, attrs)
	if err != nil {
		return err
	}

	oldUUID, ok := m.installedUUID(prefix)

	if ok {
		if err := m.server.DeletePath(apiutil.DeletePathRequest{UUIDs: []uuid.UUID{oldUUID}}); err != nil {
			return m.pathOpError(operation, prefix, fmt.Errorf("deleting previous path: %w", err))
		}
		// Forget the deleted path now so a failed AddPath below does not
		// leave a stale UUID behind.
		m.clearInstalledUUID(prefix)
	}

	resps, err := m.server.AddPath(apiutil.AddPathRequest{
		Paths: []*apiutil.Path{path},
	})
	if err != nil {
		return m.pathOpError(operation, prefix, err)
	}
	if len(resps) == 0 {
		return m.pathOpError(operation, prefix, fmt.Errorf("empty add-path response"))
	}
	if resps[0].Error != nil {
		return m.pathOpError(operation, prefix, resps[0].Error)
	}
	newUUID := resps[0].UUID

	m.storeInstalledUUID(prefix, newUUID)

	m.syncRouteStateMetric(context.Background(), prefix)
	slog.Info(
		"BGP "+operation,
		"prefix", prefix,
		"prepend", attrs.ASPathPrepend,
		"communities", attrs.Communities,
		"uuid", newUUID.String(),
	)
	return nil
}

func (m *Manager) pathOpError(operation, prefix string, err error) error {
	peerCtx := m.peerContext(context.Background())
	slog.Error(
		"BGP route operation failed",
		"operation", operation,
		"prefix", prefix,
		"error", err,
		"peers", peerCtx,
	)
	return fmt.Errorf("%s prefix %q failed (peers: %s): %w", operation, prefix, peerCtx, err)
}

func (m *Manager) peerContext(ctx context.Context) string {
	peerStates := m.GetPeerStates(ctx)
	if len(peerStates) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(peerStates))
	for _, p := range peerStates {
		name := p.Name
		if name == "" {
			name = "unknown"
		}
		addr := p.Address
		if addr == "" {
			addr = "unknown"
		}
		parts = append(parts, fmt.Sprintf("%s(%s,asn=%d,state=%s)", name, addr, p.PeerASN, p.SessionState))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func (m *Manager) GetPeerStates(ctx context.Context) []model.PeerStatus {
	var peers []model.PeerStatus
	if err := m.server.ListPeer(ctx, &api.ListPeerRequest{}, func(p *api.Peer) {
		state := "unknown"
		if p.State != nil {
			state = strings.ToLower(strings.TrimPrefix(p.State.SessionState.String(), "SESSION_STATE_"))
		}
		name := ""
		addr := ""
		peerASN := uint32(0)
		if p.Conf != nil {
			name = p.Conf.Description
			addr = p.Conf.NeighborAddress
			peerASN = p.Conf.PeerAsn
		}
		required := true
		for _, n := range m.cfg.BGP.Neighbors {
			if n.Address == addr {
				if n.Required != nil {
					required = *n.Required
				}
				if name == "" {
					name = n.Name
				}
				break
			}
		}
		peers = append(peers, model.PeerStatus{
			Name: name, Address: addr, PeerASN: peerASN,
			SessionState: state, Required: required,
		})
	}); err != nil {
		slog.Error("failed to list BGP peers", "error", err)
	}
	return peers
}

func (m *Manager) Stop(ctx context.Context) {
	m.server.Stop()
	slog.Info("BGP server stopped")
}

func (m *Manager) Server() *server.BgpServer { return m.server }

func (m *Manager) buildPath(prefix string, attrs model.RouteAttrs) (*apiutil.Path, error) {
	pfx, err := netip.ParsePrefix(prefix)
	if err != nil {
		return nil, fmt.Errorf("invalid prefix %q: %w", prefix, err)
	}
	nlri, err := bgppacket.NewIPAddrPrefix(pfx.Masked())
	if err != nil {
		return nil, fmt.Errorf("building nlri: %w", err)
	}

	family := bgppacket.RF_IPv4_UC
	if pfx.Addr().Is6() {
		family = bgppacket.RF_IPv6_UC
	}

	nextHopAddr, err := m.nextHopFor(family)
	if err != nil {
		return nil, err
	}

	nh, err := bgppacket.NewPathAttributeNextHop(nextHopAddr)
	if err != nil {
		return nil, fmt.Errorf("building next-hop attribute: %w", err)
	}

	// GoBGP prepends the local ASN once on eBGP export, so a plain
	// announcement carries an empty AS_PATH and pessimization only adds the
	// extra prepends. iBGP peers never get prepends.
	asPathParams := []bgppacket.AsPathParamInterface{}
	if attrs.ASPathPrepend > 0 && !m.hasIBGPPeer() {
		asPathParams = append(asPathParams, bgppacket.NewAs4PathParam(
			bgppacket.BGP_ASPATH_ATTR_TYPE_SEQ,
			buildASPath(m.localASN, attrs.ASPathPrepend),
		))
	}
	asPath := bgppacket.NewPathAttributeAsPath(asPathParams)

	pathAttrs := []bgppacket.PathAttributeInterface{
		bgppacket.NewPathAttributeOrigin(bgppacket.BGP_ORIGIN_ATTR_TYPE_IGP),
		nh,
		asPath,
	}

	if len(attrs.Communities) > 0 {
		comms, err := parseCommunities(attrs.Communities)
		if err != nil {
			return nil, err
		}
		pathAttrs = append(pathAttrs, bgppacket.NewPathAttributeCommunities(comms))
	}

	return &apiutil.Path{
		Family: family,
		Nlri:   nlri,
		Attrs:  pathAttrs,
	}, nil
}

// nextHopFor returns the next-hop address appropriate for the given route
// family. For IPv4 the router local_address is preferred when it is IPv4,
// falling back to the router-id (always IPv4). For IPv6 the router
// local_address_ipv6 must be an IPv6 address (enforced at config validation time).
func (m *Manager) nextHopFor(family bgppacket.Family) (netip.Addr, error) {
	if family == bgppacket.RF_IPv6_UC {
		if m.cfg.Router.LocalAddressIPv6 == "" {
			return netip.Addr{}, fmt.Errorf("IPv6 route requires router.local_address_ipv6 to be set")
		}
		addr, err := netip.ParseAddr(m.cfg.Router.LocalAddressIPv6)
		if err != nil {
			return netip.Addr{}, fmt.Errorf("invalid next-hop %q: %w", m.cfg.Router.LocalAddressIPv6, err)
		}
		if !addr.Is6() {
			return netip.Addr{}, fmt.Errorf("IPv6 route requires an IPv6 router.local_address_ipv6, got %q", m.cfg.Router.LocalAddressIPv6)
		}
		return addr, nil
	}

	nextHop := m.cfg.Router.LocalAddress
	if addr, err := netip.ParseAddr(nextHop); err != nil || !addr.Is4() {
		nextHop = m.cfg.Router.RouterID
	}
	addr, err := netip.ParseAddr(nextHop)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("invalid next-hop %q: %w", nextHop, err)
	}
	return addr, nil
}

func (m *Manager) hasIBGPPeer() bool {
	for _, n := range m.cfg.BGP.Neighbors {
		if n.PeerASN == m.localASN {
			return true
		}
	}
	return false
}

// buildPeerAfiSafis returns the address family list enabled on a peer. IPv4
// unicast is always enabled; IPv6 unicast is enabled only when at least one
// configured VIP is an IPv6 prefix.
func (m *Manager) buildPeerAfiSafis() []*api.AfiSafi {
	afs := []*api.AfiSafi{{
		Config: &api.AfiSafiConfig{
			Family:  &api.Family{Afi: api.Family_AFI_IP, Safi: api.Family_SAFI_UNICAST},
			Enabled: true,
		},
	}}
	if m.wantsIPv6() {
		afs = append(afs, &api.AfiSafi{
			Config: &api.AfiSafiConfig{
				Family:  &api.Family{Afi: api.Family_AFI_IP6, Safi: api.Family_SAFI_UNICAST},
				Enabled: true,
			},
		})
	}
	return afs
}

// wantsIPv6 reports whether peers negotiate IPv6 unicast. The address
// families are fixed when the sessions open, while VIPs can be added by a
// reload, so the decision follows router.local_address_ipv6 (restart-only,
// and required for any IPv6 VIP) rather than the VIP list at startup.
func (m *Manager) wantsIPv6() bool {
	if m.cfg.Router.LocalAddressIPv6 != "" {
		return true
	}
	for _, v := range m.cfg.VIPs {
		if pfx, err := netip.ParsePrefix(v.Prefix); err == nil && pfx.Addr().Is6() {
			return true
		}
	}
	return false
}

func (m *Manager) installedUUID(prefix string) (uuid.UUID, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.installedRouteUUID[prefix]
	return id, ok
}

func (m *Manager) storeInstalledUUID(prefix string, id uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.installedRouteUUID[prefix] = id
}

func (m *Manager) clearInstalledUUID(prefix string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.installedRouteUUID, prefix)
}

// buildASPath returns the local ASN repeated prepend times. GoBGP adds the
// regular local ASN hop itself on eBGP export.
func buildASPath(localASN uint32, prepend int) []uint32 {
	path := make([]uint32, max(prepend, 0))
	for i := range path {
		path[i] = localASN
	}
	return path
}

func parseCommunities(strs []string) ([]uint32, error) {
	comms := make([]uint32, 0, len(strs))
	for _, s := range strs {
		parts := strings.SplitN(s, ":", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid community %q", s)
		}
		high, err := strconv.ParseUint(parts[0], 10, 16)
		if err != nil {
			return nil, fmt.Errorf("invalid community %q: %w", s, err)
		}
		low, err := strconv.ParseUint(parts[1], 10, 16)
		if err != nil {
			return nil, fmt.Errorf("invalid community %q: %w", s, err)
		}
		comms = append(comms, uint32(high<<16|low))
	}
	return comms, nil
}
