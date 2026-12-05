package agent

import (
	"sync"
	"time"

	"athena/internal/domain"
)

const defaultSubscriberBuffer = 64

// Broker is a thread-safe in-memory SSE event pub/sub hub keyed by job ID.
type Broker struct {
	mu      sync.RWMutex
	subs    map[string]map[uint64]chan domain.AgentEvent
	nextID  uint64
	bufSize int
}

// NewBroker constructs a Broker with buffered subscriber channels.
func NewBroker() *Broker {
	return &Broker{
		subs:    make(map[string]map[uint64]chan domain.AgentEvent),
		bufSize: defaultSubscriberBuffer,
	}
}

// Subscribe registers a listener for jobID and returns a receive-only event
// channel along with an idempotent unsubscribe function.
func (b *Broker) Subscribe(jobID string) (<-chan domain.AgentEvent, func()) {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	ch := make(chan domain.AgentEvent, b.bufSize)
	if b.subs[jobID] == nil {
		b.subs[jobID] = make(map[uint64]chan domain.AgentEvent)
	}
	b.subs[jobID][id] = ch
	b.mu.Unlock()

	unsubscribe := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		jobSubs, ok := b.subs[jobID]
		if !ok {
			return
		}
		subCh, exists := jobSubs[id]
		if !exists {
			return
		}
		delete(jobSubs, id)
		if len(jobSubs) == 0 {
			delete(b.subs, jobID)
		}
		close(subCh)
	}

	return ch, unsubscribe
}

// Publish fans out ev to all active subscribers for ev.JobID using non-blocking
// sends so slow clients never stall the agent runner.
func (b *Broker) Publish(ev domain.AgentEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	for _, ch := range b.subs[ev.JobID] {
		select {
		case ch <- ev:
		default:
			// Drop event for slow subscriber to prevent blocking the runner.
		}
	}
}

// CloseJob closes and removes all subscriber channels registered for jobID.
func (b *Broker) CloseJob(jobID string) {
	b.mu.Lock()
	jobSubs, ok := b.subs[jobID]
	if ok {
		delete(b.subs, jobID)
	}
	b.mu.Unlock()

	for _, ch := range jobSubs {
		close(ch)
	}
}
