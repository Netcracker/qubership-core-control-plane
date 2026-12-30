package ratelimit

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/hashicorp/go-memdb"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/dao"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/entity"
	mock_dao "github.com/netcracker/qubership-core-control-plane/control-plane/v2/test/mock/dao"
	"github.com/stretchr/testify/require"
)

func TestRateLimitGatewayLookups(t *testing.T) {
	for _, operation := range []string{"save", "delete", "conflict"} {
		t.Run(operation, func(t *testing.T) {
			repo := mock_dao.NewMockDao(gomock.NewController(t))
			svc := NewService(repo, &BusMock{}, entity.NewService("v1"))
			limit := &domain.RateLimit{Name: "burst", Priority: domain.Project, LimitRequestsPerSecond: 10}
			repo.EXPECT().WithWTx(gomock.Any()).DoAndReturn(func(fn func(dao.Repository) error) ([]memdb.Change, error) {
				return nil, fn(repo)
			})
			repo.EXPECT().FindRoutesByRateLimit("burst").Return([]*domain.Route{{VirtualHostId: 1}, {VirtualHostId: 1}}, nil)
			repo.EXPECT().FindAllVirtualHosts().Return([]*domain.VirtualHost{
				{Id: 1, RouteConfigurationId: 10},
				{Id: 2, RouteConfigurationId: 10, RateLimitId: "burst"},
				{Id: 3, RouteConfigurationId: 11, RateLimitId: "burst"},
				{Id: 4, RouteConfigurationId: 12},
			}, nil)
			for _, id := range []int32{10, 11} {
				repo.EXPECT().FindRouteConfigById(id).Return(&domain.RouteConfiguration{NodeGroupId: domain.PublicGateway}, nil)
			}
			if operation == "conflict" {
				repo.EXPECT().FindNodeGroupByName(domain.PublicGateway).Return(&domain.NodeGroup{GlobalRateLimit: "active"}, nil)
				require.ErrorContains(t, svc.saveRateLimit(context.Background(), limit), "GlobalRateLimit")
				return
			}
			repo.EXPECT().SaveEnvoyConfigVersion(gomock.Any()).DoAndReturn(func(version *domain.EnvoyConfigVersion) error {
				require.Equal(t, domain.PublicGateway, version.NodeGroup)
				require.Equal(t, domain.RouteConfigurationTable, version.EntityType)
				return nil
			})
			if operation == "delete" {
				repo.EXPECT().DeleteRateLimitByNameAndPriority(limit.Name, limit.Priority).Return(nil)
				require.NoError(t, svc.deleteRateLimit(context.Background(), limit))
				return
			}
			repo.EXPECT().FindNodeGroupByName(domain.PublicGateway).Return(&domain.NodeGroup{}, nil)
			repo.EXPECT().SaveRateLimit(limit).Return(nil)
			require.NoError(t, svc.saveRateLimit(context.Background(), limit))
		})
	}
}
