package health

import (
	"fmt"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/clustering"
	"github.com/stretchr/testify/assert"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func Test_CheckReadiness_MasterNotReadyAndNoDataLoaded_NotReady(t *testing.T) {
	service := HealthService{}
	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Master)
	result := service.CheckReadiness()
	assert.Equal(t, NotReady, result.Status)
	assert.Equal(t, clustering.Master, result.Role)
}

func Test_CheckReadiness_MasterNotReadyButHasLoadedData_NotReady(t *testing.T) {
	service := HealthService{}
	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Master)
	clustering.CurrentNodeState.SetMasterReady()
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Master)

	result := service.CheckReadiness()
	assert.Equal(t, Ready, result.Status)
	assert.Equal(t, clustering.Master, result.Role)
}

func Test_CheckReadiness_MasterReady_Ready(t *testing.T) {
	service := HealthService{}
	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Master)
	clustering.CurrentNodeState.SetMasterReady()

	result := service.CheckReadiness()
	assert.Equal(t, Ready, result.Status)
	assert.Equal(t, clustering.Master, result.Role)
}

func Test_CheckReadiness_MasterHasErrors_Ready(t *testing.T) {
	service := HealthService{}
	node := clustering.NodeInfo{}
	clustering.AppendFatal(fmt.Errorf("some error"))

	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Master)
	clustering.CurrentNodeState.SetMasterReady()

	result := service.CheckReadiness()
	assert.Equal(t, Ready, result.Status)
	assert.Equal(t, clustering.Master, result.Role)
}

func Test_CheckReadiness_SlaveWithReceiverStarted_Ready(t *testing.T) {
	service := NewHealthService(&ConfiguratorMock{true})
	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Slave)

	result := service.CheckReadiness()
	assert.Equal(t, Ready, result.Status)
	assert.Equal(t, clustering.Slave, result.Role)
}

type ConfiguratorMock struct {
	IsStarted bool
}

func (c ConfiguratorMock) SetUpNodesCommunication(info clustering.NodeInfo, role clustering.Role) error {
	return nil
}

func (c ConfiguratorMock) IsReceiverStarted() bool {
	return c.IsStarted
}

func Test_CheckReadiness_SlaveWithReceiverNotStarted_NotReady(t *testing.T) {
	service := NewHealthService(&ConfiguratorMock{false})
	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Slave)

	result := service.CheckReadiness()
	assert.Equal(t, NotReady, result.Status)
	assert.Equal(t, clustering.Slave, result.Role)
}

func Test_CheckReadiness_Phantom_Ready(t *testing.T) {
	service := NewHealthService(&ConfiguratorMock{true})
	clustering.AppendFatal(fmt.Errorf("some error"))

	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Phantom)

	result := service.CheckReadiness()
	assert.Equal(t, Ready, result.Status)
	assert.Equal(t, clustering.Phantom, result.Role)
}

func Test_CheckLiveness_NodeHasErrorButNotInitMasterError_Problem(t *testing.T) {
	service := NewHealthService(&ConfiguratorMock{true})
	clustering.AppendFatal(fmt.Errorf("some error"))

	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Master)

	result := service.CheckLiveness()
	assert.Equal(t, Problem, result.Status)
	assert.Equal(t, clustering.Master, result.Role)
}

func Test_CheckLiveness_NodeHasNoErrors_Up(t *testing.T) {
	clustering.CleanFatalErrors()
	service := NewHealthService(&ConfiguratorMock{true})

	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Master)

	result := service.CheckLiveness()
	assert.Equal(t, Up, result.Status)
	assert.Equal(t, clustering.Master, result.Role)
}

func Test_CheckLiveness_HasMaterInitError_Up(t *testing.T) {
	clustering.CleanFatalErrors()
	service := NewHealthService(&ConfiguratorMock{true})
	clustering.AppendFatal(clustering.NewInitMasterError(fmt.Errorf("some error")))

	node := clustering.NodeInfo{}
	clustering.CurrentNodeState.ChangeNodeState(node, clustering.Master)

	result := service.CheckLiveness()
	assert.Equal(t, Up, result.Status)
	assert.Equal(t, clustering.Master, result.Role)
}

func Test_CheckLiveness_SlaveWithoutReceiver(t *testing.T) {
	clustering.CleanFatalErrors()
	configurator := &ConfiguratorMock{false}
	service := NewHealthService(configurator)
	service.receiverGracePeriod = 50 * time.Millisecond
	clustering.CurrentNodeState.ChangeNodeState(clustering.NodeInfo{}, clustering.Slave)

	// the receiver may still be starting: no problem yet
	assert.Equal(t, Up, service.CheckLiveness().Status)

	// the receiver is still missing after the grace period: liveness must fail
	time.Sleep(100 * time.Millisecond)
	result := service.CheckLiveness()
	assert.Equal(t, Problem, result.Status)
	assert.Equal(t, clustering.Slave, result.Role)
	assert.True(t, service.receiverMissingLogged, "the problem is logged once the grace period is crossed")
	assert.Equal(t, Problem, service.CheckLiveness().Status, "the following probes keep failing")

	// the receiver started: the node is alive again and the state is cleared
	configurator.IsStarted = true
	assert.Equal(t, Up, service.CheckLiveness().Status)
	assert.True(t, service.receiverMissingSince.IsZero())
	assert.False(t, service.receiverMissingLogged)

	// the receiver is lost again: the grace period starts from scratch
	configurator.IsStarted = false
	assert.Equal(t, Up, service.CheckLiveness().Status)

	// a master has no receiver and must never be reported because of it
	clustering.CurrentNodeState.ChangeNodeState(clustering.NodeInfo{}, clustering.Master)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, Up, service.CheckLiveness().Status)
}

// FlappingConfiguratorMock is a thread-safe configurator whose receiver state is toggled
// from another goroutine while the probes are running
type FlappingConfiguratorMock struct {
	started atomic.Bool
}

func (c *FlappingConfiguratorMock) SetUpNodesCommunication(info clustering.NodeInfo, role clustering.Role) error {
	return nil
}

func (c *FlappingConfiguratorMock) IsReceiverStarted() bool {
	return c.started.Load()
}

func (c *FlappingConfiguratorMock) SetStarted(started bool) {
	c.started.Store(started)
}

// The receiver observation and the timer update must be one serialized unit: a probe must
// never fail because a concurrent probe cleared the timer between its initialization and its
// read (the elapsed time would then be computed from the zero time)
func Test_CheckLiveness_ConcurrentProbes_NoSpuriousProblem(t *testing.T) {
	clustering.CleanFatalErrors()
	configurator := &FlappingConfiguratorMock{}
	service := NewHealthService(configurator)
	service.receiverGracePeriod = 50 * time.Millisecond
	clustering.CurrentNodeState.ChangeNodeState(clustering.NodeInfo{}, clustering.Slave)

	// the receiver drops and recovers many times, always within the grace period, so no probe
	// may report a problem at all
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				configurator.SetStarted(false)
				time.Sleep(3 * time.Millisecond)
				configurator.SetStarted(true)
				time.Sleep(3 * time.Millisecond)
			}
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				assert.Equal(t, Up, service.CheckLiveness().Status,
					"the missing intervals are shorter than the grace period, no probe may report a problem")
			}
		}()
	}
	wg.Wait()
	close(stop)

	// the receiver is stable again: the state must be fully cleared
	configurator.SetStarted(true)
	assert.Equal(t, Up, service.CheckLiveness().Status)
	assert.True(t, service.receiverMissingSince.IsZero())
	assert.False(t, service.receiverMissingLogged)
}
