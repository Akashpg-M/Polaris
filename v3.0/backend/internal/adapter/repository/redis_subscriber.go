package repository

import (
	"context"
	"math/rand"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type RedisSubscriberState struct {
	Running        bool      `json:"running"`
	Connected      bool      `json:"connected"`
	LastSuccess    time.Time `json:"last_success,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	ReconnectCount uint64    `json:"reconnect_count"`
}

type redisSubscription interface {
	Receive(context.Context) (interface{}, error)
	ReceiveMessage(context.Context) (*redis.Message, error)
	Close() error
}

type redisSubscriptionFactory func(context.Context, string) redisSubscription

type ResilientRedisSubscriber struct {
	factory redisSubscriptionFactory
	channel string
	minWait time.Duration
	maxWait time.Duration

	mu    sync.RWMutex
	state RedisSubscriberState
}

func NewResilientRedisSubscriber(client *redis.Client, channel string) *ResilientRedisSubscriber {
	return newResilientRedisSubscriber(func(ctx context.Context, channel string) redisSubscription {
		return client.Subscribe(ctx, channel)
	}, channel, 100*time.Millisecond, 5*time.Second)
}

func newResilientRedisSubscriber(factory redisSubscriptionFactory, channel string, minWait, maxWait time.Duration) *ResilientRedisSubscriber {
	return &ResilientRedisSubscriber{factory: factory, channel: channel, minWait: minWait, maxWait: maxWait}
}

func (s *ResilientRedisSubscriber) Run(ctx context.Context, consume func(*redis.Message)) {
	s.setRunning(true)
	defer s.setRunning(false)
	wait := s.minWait
	for ctx.Err() == nil {
		subscription := s.factory(ctx, s.channel)
		if _, err := subscription.Receive(ctx); err != nil {
			_ = subscription.Close()
			if !s.failed(ctx, err, wait) {
				return
			}
			wait = nextSubscriberWait(wait, s.maxWait)
			continue
		}
		s.connected()
		wait = s.minWait
		for ctx.Err() == nil {
			message, err := subscription.ReceiveMessage(ctx)
			if err != nil {
				_ = subscription.Close()
				if !s.failed(ctx, err, wait) {
					return
				}
				wait = nextSubscriberWait(wait, s.maxWait)
				break
			}
			s.succeeded()
			consume(message)
		}
	}
}

func (s *ResilientRedisSubscriber) Healthy() bool {
	state := s.State()
	return state.Running && state.Connected
}

func (s *ResilientRedisSubscriber) State() RedisSubscriberState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

func (s *ResilientRedisSubscriber) setRunning(running bool) {
	s.mu.Lock()
	s.state.Running = running
	if !running {
		s.state.Connected = false
	}
	s.mu.Unlock()
}

func (s *ResilientRedisSubscriber) connected() {
	s.mu.Lock()
	s.state.Connected = true
	s.state.LastSuccess = time.Now().UTC()
	s.state.LastError = ""
	s.mu.Unlock()
}

func (s *ResilientRedisSubscriber) succeeded() {
	s.mu.Lock()
	s.state.LastSuccess = time.Now().UTC()
	s.mu.Unlock()
}

func (s *ResilientRedisSubscriber) failed(ctx context.Context, err error, wait time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	s.mu.Lock()
	s.state.Connected = false
	s.state.LastError = err.Error()
	s.state.ReconnectCount++
	s.mu.Unlock()
	jitter := time.Duration(rand.Int63n(max(int64(wait/2), 1)))
	timer := time.NewTimer(wait + jitter)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func nextSubscriberWait(current, maximum time.Duration) time.Duration {
	current *= 2
	if current > maximum {
		return maximum
	}
	return current
}
