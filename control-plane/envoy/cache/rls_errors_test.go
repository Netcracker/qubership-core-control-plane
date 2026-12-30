package cache_test

import (
	"errors"
	"testing"

	cache "github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/golang/mock/gomock"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	cp "github.com/netcracker/qubership-core-control-plane/control-plane/v2/envoy/cache"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/envoy/cache/action"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/envoy/cache/builder/common"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/envoy/cache/builder/listener"
	mock_dao "github.com/netcracker/qubership-core-control-plane/control-plane/v2/test/mock/dao"
	"github.com/netcracker/qubership-core-lib-go/v3/configloader"
	"github.com/stretchr/testify/require"
)

func TestGatewayRejectsCorruptStoredRateLimit(t *testing.T) {
	configloader.Init(configloader.EnvPropertySource())
	const gateway = domain.PrivateGateway
	const invalid = `{"domain":`
	builder := listener.NewGatewayListenerBuilder(common.NewEnvoyProxyProperties())
	l, err := builder.BuildListener(&domain.Listener{
		Name: "gateway", NodeGroupId: gateway, BindHost: "0.0.0.0", BindPort: "8080",
		RouteConfigurationName: "routes", GlobalRateLimit: invalid,
	}, "", false)
	require.Error(t, err)
	require.Nil(t, l)

	repo := mock_dao.NewMockDao(gomock.NewController(t))
	repo.EXPECT().FindNodeGroupByName(gateway).Return(&domain.NodeGroup{Name: gateway, GlobalRateLimit: invalid}, nil)
	manager := cp.NewUpdateManager(repo, cache.NewSnapshotCache(false, cache.IDHash{}, nil), nil)
	err = manager.UpdateSnapshot(gateway, action.NewCompositeUpdateAction(nil))
	require.Error(t, err)
}

func TestGatewaySnapshotPropagatesLookupFailure(t *testing.T) {
	repo := mock_dao.NewMockDao(gomock.NewController(t))
	failure := errors.New("gateway unavailable")
	repo.EXPECT().FindNodeGroupByName(domain.PublicGateway).Return(nil, failure)
	manager := cp.NewUpdateManager(repo, cache.NewSnapshotCache(false, cache.IDHash{}, nil), nil)
	require.ErrorIs(t, manager.UpdateSnapshot(domain.PublicGateway, action.NewCompositeUpdateAction(nil)), failure)
}
