package network

import (
	"runtime"
	"testing"
	"time"

	"github.com/openziti/ziti/v2/controller/config"
	"github.com/openziti/ziti/v2/controller/event"
	"github.com/openziti/ziti/v2/controller/model"
	"github.com/pkg/errors"

	"github.com/openziti/foundation/v2/versions"
	"github.com/openziti/identity"
	"github.com/openziti/metrics"
	"github.com/openziti/transport/v2/tcp"
	"github.com/openziti/ziti/v2/common/logcontext"
	"github.com/openziti/ziti/v2/controller/command"
	"github.com/openziti/ziti/v2/controller/db"
	"github.com/openziti/ziti/v2/controller/models"
	"github.com/openziti/ziti/v2/controller/storage/boltz"
	"github.com/openziti/ziti/v2/controller/xt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testConfig struct {
	raftEnabled     bool
	raftLeader      bool
	ctx             *db.TestContext
	options         *config.NetworkConfig
	metricsRegistry metrics.Registry
	versionProvider versions.VersionProvider
	closeNotify     chan struct{}
}

func (self *testConfig) RenderJsonConfig() (string, error) {
	panic(errors.New("not implemented"))
}

func newTestConfig(ctx *model.TestContext) *testConfig {
	options := config.DefaultNetworkConfig()
	options.MinRouterCost = 0

	closeNotify := make(chan struct{})
	return &testConfig{
		ctx:             ctx.TestContext,
		options:         options,
		metricsRegistry: metrics.NewRegistry("test", nil),
		versionProvider: NewVersionProviderTest(),
		closeNotify:     closeNotify,
	}
}

func (self *testConfig) GetEventDispatcher() event.Dispatcher {
	return event.DispatcherMock{}
}

func (self *testConfig) GetId() *identity.TokenId {
	return &identity.TokenId{Token: "test"}
}

func (self *testConfig) GetMetricsRegistry() metrics.Registry {
	return self.metricsRegistry
}

func (self *testConfig) GetOptions() *config.NetworkConfig {
	return self.options
}

func (self *testConfig) GetCommandDispatcher() command.Dispatcher {
	return &command.LocalDispatcher{
		Limiter: command.NoOpRateLimiter{},
	}
}

func (self *testConfig) GetDb() boltz.Db {
	return self.ctx.GetDb()
}

func (self *testConfig) GetVersionProvider() versions.VersionProvider {
	return self.versionProvider
}

func (self *testConfig) GetCloseNotify() <-chan struct{} {
	return self.closeNotify
}

func (self *testConfig) IsRaftEnabled() bool {
	return self.raftEnabled
}

func (self *testConfig) IsRaftLeader() bool {
	return self.raftLeader
}

func TestNetwork_parseServiceAndIdentity(t *testing.T) {
	req := require.New(t)
	instanceId, serviceId := parseInstanceIdAndService("hello")
	req.Equal("", instanceId)
	req.Equal("hello", serviceId)

	instanceId, serviceId = parseInstanceIdAndService("@hello")
	req.Equal("", instanceId)
	req.Equal("hello", serviceId)

	instanceId, serviceId = parseInstanceIdAndService("a@hello")
	req.Equal("a", instanceId)
	req.Equal("hello", serviceId)

	instanceId, serviceId = parseInstanceIdAndService("bar@hello")
	req.Equal("bar", instanceId)
	req.Equal("hello", serviceId)

	instanceId, serviceId = parseInstanceIdAndService("@@hello")
	req.Equal("", instanceId)
	req.Equal("@hello", serviceId)

	instanceId, serviceId = parseInstanceIdAndService("a@@hello")
	req.Equal("a", instanceId)
	req.Equal("@hello", serviceId)

	instanceId, serviceId = parseInstanceIdAndService("a@foo@hello")
	req.Equal("a", instanceId)
	req.Equal("foo@hello", serviceId)
}

func TestCreateCircuit(t *testing.T) {
	ctx := model.NewTestContext(t)
	defer ctx.Cleanup()

	config := newTestConfig(ctx)
	defer close(config.closeNotify)

	network, err := NewNetwork(config, ctx)
	assert.Nil(t, err)

	addr := "tcp:0.0.0.0:0"
	transportAddr, err := tcp.AddressParser{}.Parse(addr)
	assert.Nil(t, err)

	r0 := model.NewRouterForTest("r0", "", transportAddr, nil, 0, false)

	svc := &model.Service{
		BaseEntity:         models.BaseEntity{Id: "svc"},
		Name:               "svc",
		TerminatorStrategy: "smartrouting",
	}

	/*
		Terminators: []*Terminator{
		{
		},
	*/
	lc := logcontext.NewContext()
	params := newCircuitParams(svc, r0)
	_, _, _, _, cerr := network.selectPath(params, svc, "", lc)
	assert.Error(t, cerr)
	assert.Equal(t, CircuitFailureNoTerminators, cerr.Cause())

	svc.Terminators = []*model.Terminator{
		{
			BaseEntity: models.BaseEntity{Id: "t0"},
			Service:    "svc",
			Router:     "r0",
			Binding:    "transport",
			Address:    "tcp:localhost:1001",
			InstanceId: "",
			Precedence: xt.Precedences.Default,
		},
	}

	_, _, _, _, cerr = network.selectPath(params, svc, "", lc)
	assert.Error(t, cerr)
	assert.Equal(t, CircuitFailureNoOnlineTerminators, cerr.Cause())

	network.Router.MarkConnected(r0)
	_, _, _, _, cerr = network.selectPath(params, svc, "", lc)
	assert.NoError(t, cerr)

	_, _, _, _, cerr = network.selectPath(params, svc, "test", lc)
	assert.Error(t, cerr)
	assert.Equal(t, CircuitFailureNoTerminators, cerr.Cause())
}

type testClientIdCircuitParams struct {
	testCreateCircuitParams
	clientId *identity.TokenId
}

func (t testClientIdCircuitParams) GetClientId() *identity.TokenId {
	return t.clientId
}

type testPeerDataCircuitParams struct {
	testClientIdCircuitParams
	peerData   xt.PeerData
	err        error
	circuitId  string
	terminator xt.CostedTerminator
}

func (t *testPeerDataCircuitParams) GetPeerData(circuitId string, terminator xt.CostedTerminator) (xt.PeerData, error) {
	t.circuitId = circuitId
	t.terminator = terminator
	return t.peerData, t.err
}

func TestEgressPeerData(t *testing.T) {
	terminator := &model.RoutingTerminator{Terminator: &model.Terminator{BaseEntity: models.BaseEntity{Id: "t0"}}}

	t.Run("params that supply no peer data send the client's", func(t *testing.T) {
		params := testClientIdCircuitParams{clientId: &identity.TokenId{Token: "client", Data: map[uint32][]byte{1: []byte("client")}}}

		peerData, err := egressPeerData(params, "circuit-1", terminator)

		assert.Nil(t, err)
		assert.Equal(t, xt.PeerData{1: []byte("client")}, peerData)
	})

	t.Run("params that supply peer data replace the client's", func(t *testing.T) {
		params := &testPeerDataCircuitParams{
			testClientIdCircuitParams: testClientIdCircuitParams{clientId: &identity.TokenId{Token: "client", Data: map[uint32][]byte{1: []byte("client")}}},
			peerData:                  xt.PeerData{2: []byte("supplied")},
		}

		peerData, err := egressPeerData(params, "circuit-1", terminator)

		assert.Nil(t, err)
		assert.Equal(t, xt.PeerData{2: []byte("supplied")}, peerData)
		assert.Equal(t, "circuit-1", params.circuitId)
		assert.Same(t, terminator, params.terminator)
	})

	t.Run("an error from the params is a circuit error that wraps it", func(t *testing.T) {
		cause := errors.New("no common mode")
		params := &testPeerDataCircuitParams{err: cause}

		peerData, err := egressPeerData(params, "circuit-1", terminator)

		assert.Nil(t, peerData)
		require.NotNil(t, err)
		assert.ErrorIs(t, err, cause)
		assert.Equal(t, CircuitFailurePeerDataRejected, err.Cause())
	})
}

type VersionProviderTest struct {
}

func (v VersionProviderTest) EncoderDecoder() versions.VersionEncDec {
	return &versions.StdVersionEncDec
}

func (v VersionProviderTest) Version() string {
	return "v0.0.0"
}

func (v VersionProviderTest) BuildDate() string {
	return time.Now().String()
}

func (v VersionProviderTest) Revision() string {
	return ""
}

func (v VersionProviderTest) AsVersionInfo() *versions.VersionInfo {
	return &versions.VersionInfo{
		Version:   v.Version(),
		Revision:  v.Revision(),
		BuildDate: v.BuildDate(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

func NewVersionProviderTest() versions.VersionProvider {
	return &VersionProviderTest{}
}

func newCircuitParams(service *model.Service, router *model.Router) model.CreateCircuitParams {
	return testCreateCircuitParams{
		svc:    service,
		router: router,
	}
}

type testCreateCircuitParams struct {
	svc    *model.Service
	router *model.Router
}

func (t testCreateCircuitParams) GetServiceId() string {
	return t.svc.Id
}

func (t testCreateCircuitParams) GetSourceRouter() *model.Router {
	return t.router
}

func (t testCreateCircuitParams) GetClientId() *identity.TokenId {
	return nil
}

func (t testCreateCircuitParams) GetCircuitTags(terminator xt.CostedTerminator) map[string]string {
	return nil
}

func (t testCreateCircuitParams) GetLogContext() logcontext.Context {
	return logcontext.NewContext()
}

func (t testCreateCircuitParams) GetDeadline() time.Time {
	return time.Now().Add(time.Second)
}

func (t testCreateCircuitParams) GetCircuitId() string {
	return ""
}

// TestIsLeader: a controller without raft speaks for the cluster on its own; with raft, only the leader
// does. Callers use this to pick one controller for work that must not be done by several, so a
// non-raft deployment answering false would leave that work undone.
func TestIsLeader(t *testing.T) {
	ctx := model.NewTestContext(t)
	defer ctx.Cleanup()

	config := newTestConfig(ctx)
	defer close(config.closeNotify)

	network, err := NewNetwork(config, ctx)
	require.NoError(t, err)

	require.True(t, network.IsLeader(), "a controller without raft is always the leader")

	config.raftEnabled = true
	require.False(t, network.IsLeader(), "with raft, a follower is not the leader")

	config.raftLeader = true
	require.True(t, network.IsLeader(), "with raft, the raft leader is the leader")
}
