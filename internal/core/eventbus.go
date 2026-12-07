package core

import (
	"strings"
	"sync"
	"sync/atomic"
)

// Event is a message on the internal bus, such as "net.stall" or
// "probe.slow". The incident detector (M6) is the main consumer.
type Event struct {
	Topic  string
	TS     int64 // UTC epoch ms
	Module string
	Data   map[string]any
}

// Bus is an in-process publish/subscribe hub. Publish never blocks: a
// subscriber that falls behind loses events, and Dropped counts them, so a
// slow consumer cannot stall a collector.
type Bus struct {
	mu      sync.RWMutex
	subs    map[uint64]*subscription
	next    uint64
	dropped atomic.Uint64
}

type subscription struct {
	prefix string
	ch     chan Event
}

func NewBus() *Bus {
	return &Bus{subs: make(map[uint64]*subscription)}
}

// Subscribe returns a channel that receives every event whose topic starts
// with prefix ("" means all), and a function that ends the subscription and
// closes the channel.
func (b *Bus) Subscribe(prefix string, buffer int) (<-chan Event, func()) {
	if buffer < 1 {
		buffer = 1
	}
	s := &subscription{prefix: prefix, ch: make(chan Event, buffer)}
	b.mu.Lock()
	id := b.next
	b.next++
	b.subs[id] = s
	b.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, id)
			b.mu.Unlock()
			close(s.ch)
		})
	}
	return s.ch, cancel
}

// Publish delivers e to every matching subscriber without blocking.
func (b *Bus) Publish(e Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, s := range b.subs {
		if !strings.HasPrefix(e.Topic, s.prefix) {
			continue
		}
		select {
		case s.ch <- e:
		default:
			b.dropped.Add(1)
		}
	}
}

// Dropped is the number of events lost to full subscriber buffers.
func (b *Bus) Dropped() uint64 { return b.dropped.Load() }
