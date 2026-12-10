package com9n

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/clustering"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/data"
	"github.com/stretchr/testify/assert"
)

type storageStub struct{}

func (storageStub) Backup() (*data.Snapshot, error) { return &data.Snapshot{}, nil }
func (storageStub) Restore(data.Snapshot) error     { return nil }

type fastRetryProvider struct{}

func (fastRetryProvider) SleepPeriodOnSnapshotSend() time.Duration { return 5 * time.Millisecond }

// publisherStub fails the first failures publishes
type publisherStub struct {
	failures  int32
	published atomic.Int32
}

func (p *publisherStub) Publish(string, interface{}) error {
	if p.published.Add(1) <= p.failures {
		return errors.New("not delivered")
	}
	return nil
}
func (p *publisherStub) Shutdown()             {}
func (p *publisherStub) Activate(string) error { return nil }
func (p *publisherStub) HasSubscribers() bool  { return true }

func TestSender_FailedPublishKeepsChangesSoNextTickSendsSnapshotAgain(t *testing.T) {
	publisher := &publisherStub{failures: 1}
	sender := NewDataSender(storageStub{}, publisher)
	sender.retryProvider = fastRetryProvider{}
	sender.HandleChangeEvent(nil) // one change to be sent

	assert.Nil(t, sender.StartSending(clustering.NodeInfo{}))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && atomic.LoadInt32(&sender.changes) != 0 {
		time.Sleep(10 * time.Millisecond)
	}
	assert.Nil(t, sender.StopSending())

	assert.Equal(t, int32(0), atomic.LoadInt32(&sender.changes), "changes are cleared after a successful publish")
	assert.GreaterOrEqual(t, publisher.published.Load(), int32(2), "the snapshot is sent again after the failed attempt")
}
