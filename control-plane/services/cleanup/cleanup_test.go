package cleanup

import (
	"fmt"
	"github.com/google/uuid"
	"github.com/hashicorp/go-memdb"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/dao"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/event/events"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/ram"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/entity"
	"github.com/stretchr/testify/assert"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCleanupRoutes_DeletesLocalDevRoutes(t *testing.T) {
	localDevNamespaceFirst := "192.168.0.1" + localDevNamespacePostfix
	localDevNamespaceSecond := "192.168.0.2" + localDevNamespacePostfix

	routeFirst := constructRoute(1, localDevNamespaceFirst, namespaceHeader)
	routeSecond := constructRoute(2, localDevNamespaceSecond, namespaceHeader)

	entityService := entity.NewService("v1")
	callback := func([]memdb.Change) error {
		return nil
	}
	inMemoryDao := dao.NewInMemDao(ram.NewStorage(), &idGeneratorMock{}, []func([]memdb.Change) error{callback})
	_, _ = inMemoryDao.WithWTx(func(dao dao.Repository) error {
		assert.Nil(t, dao.SaveDeploymentVersion(&domain.DeploymentVersion{Version: "v1", Stage: domain.ActiveStage}))
		assert.Nil(t, entityService.PutRoutes(dao, []*domain.Route{routeFirst, routeSecond}))
		return nil
	})

	routesFromDB, err := inMemoryDao.FindAllRoutes()
	assert.Nil(t, err)
	assert.Len(t, routesFromDB, 2)

	var cleanupService RoutesCleanupService = localDevCleanupService{
		dao:           inMemoryDao,
		entityService: entityService,
	}

	err = cleanupService.CleanupRoutes()
	assert.Nil(t, err)

	routesFromDB, err = inMemoryDao.FindAllRoutes()
	assert.Len(t, routesFromDB, 0)
}

func TestCleanupRoutes_DeletesOnlyLocalDevRoutes(t *testing.T) {
	localDevNamespace := "192.168.0.1" + localDevNamespacePostfix

	localDevRoute := constructRoute(1, localDevNamespace, namespaceHeader)
	routeWithoutLocalDevNamespace := constructRoute(2, "my-namespace", namespaceHeader)
	routeWithLocalDevNamespace := constructRoute(3, localDevNamespace, "my-header")

	routes := []*domain.Route{
		localDevRoute, routeWithoutLocalDevNamespace, routeWithLocalDevNamespace,
	}

	entityService := entity.NewService("v1")
	callback := func([]memdb.Change) error {
		return nil
	}
	inMemoryDao := dao.NewInMemDao(ram.NewStorage(), &idGeneratorMock{}, []func([]memdb.Change) error{callback})
	_, _ = inMemoryDao.WithWTx(func(dao dao.Repository) error {
		assert.Nil(t, dao.SaveDeploymentVersion(&domain.DeploymentVersion{Version: "v1", Stage: domain.ActiveStage}))
		assert.Nil(t, entityService.PutRoutes(dao, routes))
		return nil
	})

	routesFromDB, err := inMemoryDao.FindAllRoutes()
	assert.Nil(t, err)
	assert.Len(t, routesFromDB, 3)

	var cleanupService RoutesCleanupService = localDevCleanupService{dao: inMemoryDao}

	err = cleanupService.CleanupRoutes()
	assert.Nil(t, err)

	routesFromDB, err = inMemoryDao.FindAllRoutes()
	assert.Nil(t, err)
	assert.Len(t, routesFromDB, 2)
}

func TestCleanupRoutes_DeletesLocalDevClusters(t *testing.T) {
	cluster := domain.Cluster{
		Name: "test-microservice||test-microservice.nip.io||test-microservice:8080",
	}
	callback := func([]memdb.Change) error {
		return nil
	}
	inMemoryDao := dao.NewInMemDao(ram.NewStorage(), &idGeneratorMock{}, []func([]memdb.Change) error{callback})
	_, err := inMemoryDao.WithWTx(func(dao dao.Repository) error {
		assert.Nil(t, dao.SaveCluster(&cluster))
		return nil
	})
	assert.Nil(t, err)

	clustersFromDB, err := inMemoryDao.FindAllClusters()
	assert.Nil(t, err)
	assert.Equal(t, 1, len(clustersFromDB))
	assert.Equal(t, cluster, *clustersFromDB[0])

	var cleanupService RoutesCleanupService = localDevCleanupService{dao: inMemoryDao}

	err = cleanupService.CleanupRoutes()
	assert.Nil(t, err)

	clustersFromDB, err = inMemoryDao.FindAllClusters()
	assert.Nil(t, err)
	assert.Empty(t, clustersFromDB)
}

func Test_RoutesCleanupWorkerImpl_computeCleanupStartupTime(t *testing.T) {
	nowTime := time.Now()
	cleanupWorker := routesCleanupWorkerImpl{
		stop:           nil,
		cleanupService: nil,
		nowFunc:        nil,
	}

	for hour := 0; hour < 24; hour++ {
		nowFunc := func() time.Time {
			return time.Date(nowTime.Year(), nowTime.Month(), nowTime.Day(), hour, nowTime.Minute(),
				nowTime.Second(), nowTime.Nanosecond(), time.Local)
		}
		cleanupWorker.nowFunc = nowFunc
		var expectedTime time.Time
		if hour < 2 {
			expectedTime = time.Date(nowTime.Year(), nowTime.Month(), nowTime.Day(), 2, 0, 0, 0, time.Local)
		} else {
			expectedTime = time.Date(nowTime.Year(), nowTime.Month(), nowTime.Day()+1, 2, 0, 0, 0, time.Local)
		}
		cleanupTime := cleanupWorker.computeCleanupStartupTime()
		assert.Equal(t, expectedTime, cleanupTime)
	}
}

func constructRoute(routeId int32, headerMatchExact, headerName string) *domain.Route {
	return &domain.Route{
		Id:   routeId,
		Uuid: uuid.New().String(),
		HeaderMatchers: []*domain.HeaderMatcher{
			{ExactMatch: headerMatchExact, Name: headerName, RouteId: routeId},
		},
		Autogenerated:            true,
		VirtualHostId:            1,
		DeploymentVersion:        "v1",
		InitialDeploymentVersion: "v1",
		RouteKey:                 "1",
	}
}

type idGeneratorMock struct {
	seq int32
}

func (generator *idGeneratorMock) Generate(uniqEntity domain.Unique) error {
	if uniqEntity.GetId() == 0 {
		uniqEntity.SetId(atomic.AddInt32(&generator.seq, 1))
	}
	return nil
}

// publishRecorder records the node groups for which change events were published and can
// simulate a delivery failure for a single node group
type publishRecorder struct {
	failFor string
	mu      sync.Mutex
	groups  []string
}

func (p *publishRecorder) Publish(topic string, data interface{}) error {
	event, ok := data.(*events.ChangeEvent)
	if !ok {
		return fmt.Errorf("unexpected event type %T", data)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.groups = append(p.groups, event.NodeGroup)
	if event.NodeGroup == p.failFor {
		return fmt.Errorf("simulated delivery failure")
	}
	return nil
}

func (p *publishRecorder) Shutdown() {}

func (p *publishRecorder) nodeGroups() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.groups...)
}

func TestCleanupRoutes_PublishesEveryNodeGroup(t *testing.T) {
	localDevNamespace := "192.168.0.1" + localDevNamespacePostfix
	localDevRoute := constructRoute(1, localDevNamespace, namespaceHeader)

	entityService := entity.NewService("v1")
	callback := func([]memdb.Change) error {
		return nil
	}
	inMemoryDao := dao.NewInMemDao(ram.NewStorage(), &idGeneratorMock{}, []func([]memdb.Change) error{callback})
	_, _ = inMemoryDao.WithWTx(func(dao dao.Repository) error {
		assert.Nil(t, dao.SaveDeploymentVersion(&domain.DeploymentVersion{Version: "v1", Stage: domain.ActiveStage}))
		assert.Nil(t, entityService.PutRoutes(dao, []*domain.Route{localDevRoute}))
		assert.Nil(t, dao.SaveNodeGroup(&domain.NodeGroup{Name: "ng-1"}))
		assert.Nil(t, dao.SaveNodeGroup(&domain.NodeGroup{Name: "ng-2"}))
		return nil
	})

	publisher := &publishRecorder{}
	var cleanupService RoutesCleanupService = localDevCleanupService{
		dao:           inMemoryDao,
		eventBus:      publisher,
		entityService: entityService,
	}

	err := cleanupService.CleanupRoutes()
	assert.Nil(t, err)
	assert.Equal(t, []string{"ng-1", "ng-2"}, publisher.nodeGroups(), "every node group gets the change event")
}

// a failed publish for one node group must not leave the other groups' updates unqueued for
// their healthy consumers: the route deletions and the Envoy version updates of all groups are
// already committed when the publishing starts
func TestCleanupRoutes_PublishesEveryNodeGroupBeforeReturningError(t *testing.T) {
	localDevNamespace := "192.168.0.1" + localDevNamespacePostfix
	localDevRoute := constructRoute(1, localDevNamespace, namespaceHeader)

	entityService := entity.NewService("v1")
	callback := func([]memdb.Change) error {
		return nil
	}
	inMemoryDao := dao.NewInMemDao(ram.NewStorage(), &idGeneratorMock{}, []func([]memdb.Change) error{callback})
	_, _ = inMemoryDao.WithWTx(func(dao dao.Repository) error {
		assert.Nil(t, dao.SaveDeploymentVersion(&domain.DeploymentVersion{Version: "v1", Stage: domain.ActiveStage}))
		assert.Nil(t, entityService.PutRoutes(dao, []*domain.Route{localDevRoute}))
		assert.Nil(t, dao.SaveNodeGroup(&domain.NodeGroup{Name: "ng-1"}))
		assert.Nil(t, dao.SaveNodeGroup(&domain.NodeGroup{Name: "ng-2"}))
		return nil
	})

	publisher := &publishRecorder{failFor: "ng-1"} // the first group fails, it must not stop the rest
	var cleanupService RoutesCleanupService = localDevCleanupService{
		dao:           inMemoryDao,
		eventBus:      publisher,
		entityService: entityService,
	}

	err := cleanupService.CleanupRoutes()
	assert.Error(t, err, "the failed publish of ng-1 must be reported")
	assert.Contains(t, err.Error(), "ng-1")
	assert.Equal(t, []string{"ng-1", "ng-2"}, publisher.nodeGroups(),
		"every node group must be attempted before the errors are returned")
}
