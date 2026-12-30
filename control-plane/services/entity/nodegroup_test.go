package entity

import (
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/dao"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestService_GetOrCreateNodeGroupWhichDoesNotExist(t *testing.T) {
	entityService, inMemDao := getService(t)
	expectedNodeGroup := "testNodeGroup"
	nodeGroup, _, err := inMemDao.WithWTxVal(func(dao dao.Repository) (interface{}, error) {
		return entityService.CreateOrUpdateNodeGroup(dao, domain.NodeGroup{Name: expectedNodeGroup})
	})
	assert.Nil(t, err)
	assert.NotNil(t, nodeGroup)
	actualNodeGroup := nodeGroup.(domain.NodeGroup)
	assert.Equal(t, expectedNodeGroup, actualNodeGroup.Name)
}

func TestService_GetOrCreateNodeGroupWhichExist(t *testing.T) {
	entityService, inMemDao := getService(t)
	expectedNodeGroup := &domain.NodeGroup{Name: "testNodeGroup"}

	_, err := inMemDao.WithWTx(func(dao dao.Repository) error {
		return dao.SaveNodeGroup(expectedNodeGroup)
	})
	assert.Nil(t, err)

	nodeGroup, _, err := inMemDao.WithWTxVal(func(dao dao.Repository) (interface{}, error) {
		return entityService.CreateOrUpdateNodeGroup(dao, *expectedNodeGroup)
	})

	assert.Nil(t, err)
	assert.NotNil(t, nodeGroup)
	actualNodeGroup := nodeGroup.(domain.NodeGroup)
	assert.Equal(t, expectedNodeGroup.Name, actualNodeGroup.Name)
}

func TestNodeGroupUpdatePreservesGlobalRateLimit(t *testing.T) {
	srv, db := getService(t)
	const config = `{"domain":"gateway.public"}`
	_, err := db.WithWTx(func(repo dao.Repository) error {
		return repo.SaveNodeGroup(&domain.NodeGroup{Name: domain.PublicGateway, GlobalRateLimit: config})
	})
	require.NoError(t, err)
	_, err = db.WithWTx(func(repo dao.Repository) error {
		_, err := srv.CreateOrUpdateNodeGroup(repo, domain.NodeGroup{
			Name: domain.PublicGateway, GatewayType: domain.Ingress, ForbidVirtualHosts: true,
		})
		return err
	})
	require.NoError(t, err)
	stored, err := db.FindNodeGroupByName(domain.PublicGateway)
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.True(t, stored.ForbidVirtualHosts)
	assert.Equal(t, config, stored.GlobalRateLimit)
}
