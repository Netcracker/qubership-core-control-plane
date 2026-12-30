package v3

import (
	"context"
	"maps"
	"net/http"
	"os"
	"testing"

	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/errorcodes"
	cfg "github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/configresources"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/ratelimit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

func TestGatewayRateLimitConflict(t *testing.T) {
	raw, err := os.ReadFile("../../../envoy/cache/testdata/global-rate-limit.yaml")
	require.NoError(t, err)
	var cr struct{ Spec map[string]any }
	require.NoError(t, yaml.Unmarshal(raw, &cr))
	local := map[string]any{"name": "burst", "priority": "PROJECT", "limitRequestPerSecond": 10}
	route := func(gateway string) map[string]any {
		rule := map[string]any{"match": map[string]any{"prefix": "/check"}, "rateLimit": "burst"}
		destination := map[string]any{"cluster": "backend", "endpoint": "http://backend:8080"}
		routes := []any{map[string]any{"destination": destination, "rules": []any{rule}}}
		host := map[string]any{"name": gateway, "hosts": []string{"*"}, "routeConfiguration": map[string]any{"version": "v1", "routes": routes}}
		return map[string]any{"gateways": []string{gateway}, "virtualServices": []any{host}}
	}
	resources := map[string]any{"RateLimit": local, "RouteConfiguration": route(domain.PublicGateway), "GlobalRateLimit": cr.Spec}
	for _, order := range [][]string{
		{"RateLimit", "RouteConfiguration", "GlobalRateLimit"},
		{"GlobalRateLimit", "RateLimit", "RouteConfiguration"},
		{"RouteConfiguration", "GlobalRateLimit", "RateLimit"},
	} {
		t.Run("reject "+order[2], func(t *testing.T) {
			routes, db := getV3Service()
			limits := ratelimit.NewService(db, routes.bus, routes.entityService)
			cfg.RegisterResources([]cfg.Resource{routes.GetRoutingRequestResource(), limits.GetRateLimitResource(), limits.GetGlobalRateLimitResource()})
			apply := func(kind string, spec any) *errorcodes.CpErrCodeError {
				_, failure := cfg.HandleConfigResource(context.Background(), cfg.ConfigResource{APIVersion: "nc.core.mesh/v3", Kind: kind, Spec: spec})
				return failure
			}
			for _, kind := range order[:2] {
				require.Nil(t, apply(kind, resources[kind]))
			}
			conflict := apply(order[2], resources[order[2]])
			require.NotNil(t, conflict)
			assert.Equal(t, http.StatusBadRequest, conflict.GetHttpCode())
			assert.Contains(t, conflict.Detail, domain.PublicGateway)
			assert.Contains(t, conflict.Detail, "burst")
			assert.Contains(t, conflict.Detail, "GlobalRateLimit")
			group, err := db.FindNodeGroupByName(domain.PublicGateway)
			require.NoError(t, err)
			require.NotNil(t, group)
			assert.Equal(t, order[2] != "GlobalRateLimit", group.GlobalRateLimit != "")
			stored, err := db.FindRateLimitByNameWithHighestPriority("burst")
			require.NoError(t, err)
			assert.Equal(t, order[2] != "RateLimit", stored != nil)
			attached, err := db.FindRoutesByRateLimit("burst")
			require.NoError(t, err)
			assert.Equal(t, order[2] != "RouteConfiguration", len(attached) > 0)
			if order[2] == "GlobalRateLimit" {
				other := maps.Clone(cr.Spec)
				other["gateways"] = []string{domain.PrivateGateway}
				require.Nil(t, apply("GlobalRateLimit", other))
				remove := maps.Clone(local)
				remove["limitRequestPerSecond"] = 0
				require.Nil(t, apply("RateLimit", remove))
			} else {
				require.Nil(t, apply("GlobalRateLimit", map[string]any{"gateways": []string{domain.PublicGateway}, "exists": false}))
			}
			require.Nil(t, apply(order[2], resources[order[2]]))
		})
	}
}
