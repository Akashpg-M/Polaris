package repository

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type receiveResult struct {
	message *redis.Message
	err     error
}

type scriptedRedisSubscription struct {
	confirmErr error
	results    []receiveResult
	index      int
}

func (s *scriptedRedisSubscription) Receive(context.Context) (interface{}, error) {
	return &redis.Subscription{}, s.confirmErr
}

func (s *scriptedRedisSubscription) ReceiveMessage(ctx context.Context) (*redis.Message, error) {
	if s.index < len(s.results) {
		result := s.results[s.index]
		s.index++
		return result.message, result.err
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *scriptedRedisSubscription) Close() error { return nil }

func TestResilientRedisSubscriberRecoversAfterRepeatedFailures(t *testing.T) {
	subscriptions := []redisSubscription{
		&scriptedRedisSubscription{results: []receiveResult{{err: errors.New("connection reset")}}},
		&scriptedRedisSubscription{confirmErr: errors.New("redis unavailable")},
		&scriptedRedisSubscription{results: []receiveResult{{message: &redis.Message{Channel: "commands", Payload: "recovered"}}}},
	}
	var mu sync.Mutex
	factoryCalls := 0
	factory := func(context.Context, string) redisSubscription {
		mu.Lock()
		defer mu.Unlock()
		index := factoryCalls
		factoryCalls++
		if index >= len(subscriptions) {
			index = len(subscriptions) - 1
		}
		return subscriptions[index]
	}
	subscriber := newResilientRedisSubscriber(factory, "commands", time.Millisecond, 4*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	received := make(chan string, 1)
	go func() {
		defer close(done)
		subscriber.Run(ctx, func(message *redis.Message) { received <- message.Payload })
	}()

	select {
	case payload := <-received:
		if payload != "recovered" {
			t.Fatalf("payload=%q", payload)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber did not recover")
	}
	state := subscriber.State()
	if !state.Running || !state.Connected || state.ReconnectCount != 2 || state.LastSuccess.IsZero() {
		t.Fatalf("unexpected recovered state: %+v", state)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("subscriber did not stop cleanly")
	}
	if subscriber.State().Running {
		t.Fatal("subscriber still reports running after cancellation")
	}
}

func TestResilientRedisSubscriberCancellationInterruptsBackoff(t *testing.T) {
	subscriber := newResilientRedisSubscriber(func(context.Context, string) redisSubscription {
		return &scriptedRedisSubscription{confirmErr: errors.New("redis unavailable")}
	}, "spatial:updates", time.Minute, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		subscriber.Run(ctx, func(*redis.Message) {})
	}()
	deadline := time.Now().Add(time.Second)
	for subscriber.State().ReconnectCount == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("cancellation did not interrupt retry backoff")
	}
}
