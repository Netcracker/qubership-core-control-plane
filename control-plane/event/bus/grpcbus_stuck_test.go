package bus

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/event/events"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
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

// A subscriber that stopped reading its channel must not block sendTerminalEvent:
// the send is bounded by subscriberSendTimeout, a warning is logged, and the bus moves on
func TestSendTerminalEvent_UnreadSubscriberDoesNotBlock(t *testing.T) {
	old := subscriberSendTimeout
	subscriberSendTimeout = 50 * time.Millisecond
	defer func() { subscriberSendTimeout = old }()

	pub := NewGRPCBusPublisher(nil)
	pub.active = true
	pub.serviceImpl = NewEventBusServerImpl(10, nil)

	full := make(chan gRPCChannelMsg, 10)
	for i := 0; i < 10; i++ {
		full <- gRPCChannelMsg{} // fill the buffer so the terminal send cannot complete
	}
	pub.serviceImpl.subs.Add(TopicChanges, full)

	done := make(chan struct{})
	go func() {
		pub.sendTerminalEvent()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sendTerminalEvent blocked on a subscriber that stopped reading")
	}
}

// A Subscribe handler that never returns keeps an RPC active, so GracefulStop of such a
// server cannot finish on its own: the same situation as a handler blocked in stream.Send
// of a client that stopped reading
type neverFinishingSubscribeServer struct {
	UnimplementedEventBusServer
	started atomic.Bool
}

func (s *neverFinishingSubscribeServer) Subscribe(topic *Topic, stream EventBus_SubscribeServer) error {
	s.started.Store(true)
	<-stream.Context().Done() // the RPC cannot finish until the server is stopped
	return nil
}

// Without active RPCs Shutdown takes the fast path: GracefulStop completes on its own,
// the server is not stopped forcibly, and the publisher is marked inactive
func TestShutdown_GracefulStopCompletes(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Cannot listen on a free port: %v", err)
	}
	server := grpc.NewServer()
	RegisterEventBusServer(server, &UnimplementedEventBusServer{})
	go func() { _ = server.Serve(lis) }()

	pub := NewGRPCBusPublisher(nil)
	pub.active = true
	pub.serviceImpl = NewEventBusServerImpl(10, nil)
	pub.gRPCServer = server

	start := time.Now()
	pub.Shutdown()
	assert.Less(t, time.Since(start), gracefulStopTimeout, "the graceful stop finished on its own, no forced stop was needed")
	assert.False(t, pub.active)
}

// A subscriber whose stream handler cannot finish (its client stopped reading and the server
// is blocked in stream.Send) must not hang Shutdown: GracefulStop is bounded by
// gracefulStopTimeout and the server is then stopped forcibly
func TestShutdown_HangingGracefulStopIsBounded(t *testing.T) {
	oldStop := gracefulStopTimeout
	gracefulStopTimeout = 200 * time.Millisecond
	defer func() { gracefulStopTimeout = oldStop }()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Cannot listen on a free port: %v", err)
	}
	handler := &neverFinishingSubscribeServer{}
	server := grpc.NewServer()
	RegisterEventBusServer(server, handler)
	go func() { _ = server.Serve(lis) }()

	// a real client with a subscription the server can never complete
	conn, err := grpc.Dial(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("Cannot dial the gRPC bus: %v", err)
	}
	defer conn.Close()
	if _, err := NewEventBusClient(conn).Subscribe(context.Background(), &Topic{Name: TopicChanges}); err != nil {
		t.Fatalf("Cannot subscribe to the gRPC bus: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !handler.started.Load() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !handler.started.Load() {
		t.Fatal("the never-finishing Subscribe handler did not start")
	}

	pub := NewGRPCBusPublisher(nil)
	pub.active = true
	pub.serviceImpl = NewEventBusServerImpl(10, nil)
	pub.gRPCServer = server

	start := time.Now()
	done := make(chan struct{})
	go func() {
		pub.Shutdown()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		server.Stop()
		t.Fatal("Shutdown did not return: the hanging GracefulStop was not stopped forcibly")
	}
	assert.GreaterOrEqual(t, time.Since(start), gracefulStopTimeout, "the graceful stop must have been interrupted by the timeout")
	assert.False(t, pub.active)
}
