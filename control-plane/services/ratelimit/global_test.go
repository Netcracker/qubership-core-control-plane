package ratelimit

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/hashicorp/go-memdb"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/dao"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/errorcodes"
	cfg "github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/configresources"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/entity"
	mock_dao "github.com/netcracker/qubership-core-control-plane/control-plane/v2/test/mock/dao"
	mock_bus "github.com/netcracker/qubership-core-control-plane/control-plane/v2/test/mock/event/bus"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

func TestGlobalRateLimitInvalidUpdatePreservesConfiguration(t *testing.T) {
	raw, err := os.ReadFile("../../envoy/cache/testdata/global-rate-limit.yaml")
	require.NoError(t, err)
	read := func(t *testing.T) map[string]any {
		t.Helper()
		var cr struct{ Spec map[string]any }
		require.NoError(t, yaml.Unmarshal(raw, &cr))
		return cr.Spec
	}
	svc := initService(t)
	resource := svc.GetGlobalRateLimitResource()
	cfg.RegisterResource(resource)
	apply := func(spec map[string]any) *errorcodes.CpErrCodeError {
		_, failure := cfg.HandleConfigResource(context.Background(), cfg.ConfigResource{
			APIVersion: resource.GetKey().APIVersion, Kind: resource.GetKey().Kind, Spec: spec,
		})
		return failure
	}
	require.Nil(t, apply(read(t)))
	before, err := svc.dao.FindNodeGroupByName(domain.PublicGateway)
	require.NoError(t, err)
	require.NotNil(t, before)
	original := before.GlobalRateLimit
	require.NotEmpty(t, original)
	for _, tc := range []struct {
		name    string
		change  func(map[string]any, map[string]any)
		message string
	}{
		{"both gateways", func(s, c map[string]any) { s["gateways"] = []string{domain.PublicGateway, domain.PrivateGateway} }, "exactly one"},
		{"internal gateway", func(s, c map[string]any) { s["gateways"] = []string{domain.InternalGateway} }, "public or private"},
		{"no descriptors", func(s, c map[string]any) { delete(s, "rate_limits") }, "rate_limits"},
		{"wrong filter type", func(s, c map[string]any) { c["@type"] = "envoy.filters.http.router" }, "invalid rate limit filter type"},
		{"unknown option", func(s, c map[string]any) { c["fail_closed"] = true }, "fail_closed"},
		{"missing timeout", func(s, c map[string]any) { delete(c, "timeout") }, "positive timeout"},
		{"missing service", func(s, c map[string]any) { delete(c, "rate_limit_service") }, "RateLimitService"},
		{"unsupported action", func(s, c map[string]any) {
			action := map[string]any{"generic_key": map[string]any{"descriptor_value": "burst"}}
			s["rate_limits"] = []any{map[string]any{"actions": []any{action}}}
		}, "request_headers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := read(t)
			tc.change(spec, spec["typed_config"].(map[string]any))
			failure := apply(spec)
			require.NotNil(t, failure)
			require.Equal(t, http.StatusBadRequest, failure.GetHttpCode())
			require.Contains(t, failure.Detail, tc.message)
			after, err := svc.dao.FindNodeGroupByName(domain.PublicGateway)
			require.NoError(t, err)
			require.NotNil(t, after)
			require.Equal(t, original, after.GlobalRateLimit)
		})
	}
}

func TestGlobalRateLimitAbortsBeforePublishing(t *testing.T) {
	const gateway = domain.PrivateGateway
	for _, stage := range []string{"gateway", "configs", "hosts", "routes", "local lookup", "local conflict", "save"} {
		t.Run(stage, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			repo := mock_dao.NewMockDao(ctrl)
			svc := NewService(repo, mock_bus.NewMockBusPublisher(ctrl), entity.NewService("v1"))
			repo.EXPECT().WithWTx(gomock.Any()).DoAndReturn(func(fn func(dao.Repository) error) ([]memdb.Change, error) {
				return nil, fn(repo)
			})
			failure := errors.New("repository unavailable")
			existing := &domain.NodeGroup{Name: gateway, GlobalRateLimit: "previous"}
			setup := func() {
				group := repo.EXPECT().FindNodeGroupByName(gateway)
				if stage == "gateway" {
					group.Return(nil, failure)
					return
				}
				group.Return(existing, nil)
				configs := repo.EXPECT().FindRouteConfigsByNodeGroupId(gateway)
				if stage == "configs" {
					configs.Return(nil, failure)
					return
				}
				configs.Return([]*domain.RouteConfiguration{{Id: 10}}, nil)
				hosts := repo.EXPECT().FindVirtualHostsByRouteConfigurationId(int32(10))
				if stage == "hosts" {
					hosts.Return(nil, failure)
					return
				}
				hosts.Return([]*domain.VirtualHost{{Id: 20, RateLimitId: "local"}}, nil)
				routes := repo.EXPECT().FindRoutesByVirtualHostId(int32(20))
				if stage == "routes" {
					routes.Return(nil, failure)
					return
				}
				routes.Return(nil, nil)
				local := repo.EXPECT().FindRateLimitByNameWithHighestPriority("local")
				if stage == "local lookup" {
					local.Return(nil, failure)
					return
				}
				if stage == "local conflict" {
					local.Return(&domain.RateLimit{Name: "local"}, nil)
					return
				}
				local.Return(nil, nil)
				repo.EXPECT().SaveNodeGroup(gomock.Any()).Return(failure)
			}
			setup()
			err := svc.applyGlobal(context.Background(), gateway, "replacement")
			require.Equal(t, "previous", existing.GlobalRateLimit)
			if stage == "local conflict" {
				require.ErrorContains(t, err, "GlobalRateLimit")
			} else {
				require.ErrorIs(t, err, failure)
			}
		})
	}
}
