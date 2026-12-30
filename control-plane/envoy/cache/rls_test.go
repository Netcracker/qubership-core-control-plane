package cache_test

import (
	"context"
	"os"
	"testing"
	"time"

	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	listener "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	ratelimit "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ratelimit/v3"
	hcm "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	upstream "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	cache "github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	resource "github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/dao"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	cp "github.com/netcracker/qubership-core-control-plane/control-plane/v2/envoy/cache"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/envoy/cache/action"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/envoy/cache/builder/rls"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/event/events"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/ram"
	cfg "github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/configresources"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/entity"
	service "github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/ratelimit"
	"github.com/netcracker/qubership-core-lib-go/v3/configloader"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

type testBus struct {
	manager *cp.UpdateManager
	count   int
}

func (b *testBus) Publish(_ string, data any) error {
	b.count++
	b.manager.HandleChangeEvent(data.(*events.ChangeEvent))
	return nil
}
func (*testBus) Shutdown() {}

type testGenerator struct{}

func (testGenerator) Generate(v domain.Unique) error { v.SetId(1); return nil }

func TestGatewayRLS(t *testing.T) {
	configloader.Init(configloader.EnvPropertySource())
	db := dao.NewInMemDao(ram.NewStorage(), testGenerator{}, nil)
	entities := entity.NewService("v1")
	snapshots := cache.NewSnapshotCache(false, cache.IDHash{}, nil)
	manager := cp.NewUpdateManager(db, snapshots, cp.DefaultEnvoyConfigurationBuilder(db, entities, nil))
	bus := &testBus{manager: manager}
	cfg.RegisterResource(service.NewService(db, bus, entities).GetGlobalRateLimitResource())
	raw, err := os.ReadFile("testdata/global-rate-limit.yaml")
	require.NoError(t, err)
	var cr struct {
		SubKind string
		Spec    map[string]any
	}
	require.NoError(t, yaml.Unmarshal(raw, &cr))
	const gateway = domain.PublicGateway
	_, err = db.WithWTx(func(repo dao.Repository) error {
		return repo.SaveListener(&domain.Listener{Name: "gateway", NodeGroupId: gateway, BindHost: "0.0.0.0", BindPort: "8080", RouteConfigurationName: "routes"})
	})
	require.NoError(t, err)
	apply := func() {
		t.Helper()
		_, failure := cfg.HandleConfigResource(context.Background(), cfg.ConfigResource{APIVersion: "nc.core.mesh/v3", Kind: cr.SubKind, Spec: cr.Spec})
		require.Nil(t, failure)
	}
	read := func(enabled bool) *ratelimit.RateLimit {
		t.Helper()
		snapshot, err := snapshots.GetSnapshot(gateway)
		require.NoError(t, err)
		require.Contains(t, snapshot.GetResources(resource.ListenerType), "gateway")
		l := snapshot.GetResources(resource.ListenerType)["gateway"].(*listener.Listener)
		cm := &hcm.HttpConnectionManager{}
		require.NoError(t, l.FilterChains[0].Filters[0].GetTypedConfig().UnmarshalTo(cm))
		names := []string{}
		for _, f := range cm.HttpFilters {
			names = append(names, f.Name)
		}
		assert.Contains(t, names, "envoy.filters.http.local_ratelimit")
		clusters := snapshot.GetResources(resource.ClusterType)
		if !enabled {
			assert.NotContains(t, names, "envoy.filters.http.ratelimit")
			assert.NotContains(t, clusters, rls.ClusterName)
			return nil
		}
		require.Equal(t, []string{"envoy.filters.http.ratelimit", "envoy.filters.http.router"}, names[len(names)-2:])
		config := &ratelimit.RateLimit{}
		require.NoError(t, cm.HttpFilters[len(names)-2].GetTypedConfig().UnmarshalTo(config))
		require.NoError(t, config.ValidateAll())
		grpc := config.RateLimitService.GrpcService.GetEnvoyGrpc()
		require.Contains(t, clusters, grpc.ClusterName)
		c := clusters[grpc.ClusterName].(*cluster.Cluster)
		require.NoError(t, c.ValidateAll())
		assert.Equal(t, cluster.Cluster_STRICT_DNS, c.GetType())
		addr := c.LoadAssignment.Endpoints[0].LbEndpoints[0].GetEndpoint().Address.GetSocketAddress()
		assert.Equal(t, grpc.Authority, addr.Address)
		assert.Equal(t, uint32(9000), addr.GetPortValue())
		options := &upstream.HttpProtocolOptions{}
		require.NoError(t, c.TypedExtensionProtocolOptions["envoy.extensions.upstreams.http.v3.HttpProtocolOptions"].UnmarshalTo(options))
		assert.NotNil(t, options.GetExplicitHttpConfig().GetHttp2ProtocolOptions())
		return config
	}
	apply()
	apply()
	assert.Equal(t, 1, bus.count)
	manager.InitConfig()
	config := read(true)
	assert.Equal(t, "public_gateway", config.StatPrefix)
	assert.Equal(t, "ratelimit.public-gateway.enabled", config.GetFilterEnabled().GetRuntimeKey())
	assert.Equal(t, uint32(100), config.GetFilterEnforced().GetDefaultValue().GetNumerator())
	assert.Equal(t, 429, int(config.GetRateLimitedStatus().GetCode()))
	assert.Equal(t, "gateway.public", config.Domain)
	assert.Equal(t, 50*time.Millisecond, config.Timeout.AsDuration())
	assert.False(t, config.FailureModeDeny)
	require.Len(t, config.RateLimits, 1)
	actions := config.RateLimits[0].Actions
	require.Len(t, actions, 4)
	for i, key := range []string{"path", "method", "token", "request_id"} {
		h := actions[i].GetRequestHeaders()
		require.NotNil(t, h)
		assert.Equal(t, key, h.DescriptorKey)
		assert.Equal(t, []string{":path", ":method", "authorization", "x-request-id"}[i], h.HeaderName)
		assert.Equal(t, i >= 2, h.SkipIfAbsent)
	}
	require.NoError(t, manager.UpdateSnapshot(gateway, action.NewDeleteAllByTypeAction("reload", resource.ClusterType)))
	read(true)
	typed := cr.Spec["typed_config"].(map[string]any)
	typed["failure_mode_deny"] = true
	typed["status_on_error"] = map[string]any{"code": 503}
	typed["timeout"] = "0.25s"
	apply()
	updated := read(true)
	assert.True(t, updated.FailureModeDeny)
	assert.Equal(t, 503, int(updated.StatusOnError.Code))
	assert.Equal(t, 250*time.Millisecond, updated.Timeout.AsDuration())
	typed["timeout"] = "bad"
	_, failure := cfg.HandleConfigResource(context.Background(), cfg.ConfigResource{APIVersion: "nc.core.mesh/v3", Kind: cr.SubKind, Spec: cr.Spec})
	require.NotNil(t, failure)
	assert.True(t, read(true).FailureModeDeny)
	typed["timeout"] = "0.05s"
	grpc := typed["rate_limit_service"].(map[string]any)["grpc_service"].(map[string]any)["envoy_grpc"].(map[string]any)
	grpc["authority"] = "rate-limiter.example"
	grpc["cluster_name"] = "outbound|9000||rate-limiter.example"
	_, failure = cfg.HandleConfigResource(context.Background(), cfg.ConfigResource{APIVersion: "nc.core.mesh/v3", Kind: cr.SubKind, Spec: cr.Spec})
	require.NotNil(t, failure)
	assert.True(t, read(true).FailureModeDeny)
	cr.Spec = map[string]any{"gateways": []string{gateway}, "exists": false}
	apply()
	apply()
	read(false)
	assert.Equal(t, 3, bus.count)
}
