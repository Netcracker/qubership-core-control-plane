package bus

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/event/events"
	"github.com/stretchr/testify/assert"
)

// A subscriber that stopped reading its channel but is still registered (its handler is on the way to Remove)
// must block neither Publish, nor Remove, nor the shutdown of the bus.
func TestPublishToDepartedSubscriber_DoesNotBlockRemoveAndTerminalEvent(t *testing.T) {
	old := subscriberSendTimeout
	subscriberSendTimeout = 50 * time.Millisecond
	defer func() { subscriberSendTimeout = old }()

	pub := NewGRPCBusPublisher(nil)
	pub.active = true
	pub.serviceImpl = NewEventBusServerImpl(10, nil)
	subs := pub.serviceImpl.subs

	departed := make(chan gRPCChannelMsg, 10) // nobody reads it
	healthy := make(chan gRPCChannelMsg, 100)
	subs.Add(TopicChanges, departed)
	subs.Add(TopicChanges, healthy)

	var wg sync.WaitGroup
	var publishErrors atomic.Int32
	wg.Add(3)
	go func() { // e.g. the cleanup, one event per node group
		defer wg.Done()
		for i := 0; i < 42; i++ {
			if err := pub.Publish(TopicChanges, &events.ChangeEvent{NodeGroup: "ng"}); err != nil {
				assert.ErrorIs(t, err, ErrSubscriberNotNotified)
				publishErrors.Add(1)
			}
		}
	}()
	go func() { // the handler of the departed subscriber leaves
		defer wg.Done()
		time.Sleep(10 * time.Millisecond)
		subs.Remove(TopicChanges, departed)
	}()
	go func() { // demotion of the node
		defer wg.Done()
		time.Sleep(20 * time.Millisecond)
		pub.sendTerminalEvent()
	}()

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Publish, Remove and sendTerminalEvent are deadlocked")
	}
	assert.Greater(t, publishErrors.Load(), int32(0), "Publish reports the subscriber that did not get the event")
	assert.GreaterOrEqual(t, len(healthy), 42, "the live subscriber got all the events")
}

func TestSubscribersCache_CallbackRunsWithoutTopicLock(t *testing.T) {
	cache := NewSubscribersCache()
	cache.Add(TopicChanges, make(chan gRPCChannelMsg))
	cache.Add(TopicChanges, make(chan gRPCChannelMsg))

	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.ForEachSubInTopic(TopicChanges, func(sub interface{}) bool {
			cache.Remove(TopicChanges, sub) // needs the write lock, must not wait for this callback to return
			return true
		})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the callback is run while the topic lock is held")
	}
	assert.Equal(t, 0, int(cache.size))
}
