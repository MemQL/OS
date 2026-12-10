// Package events shares a source listener among callers observing the same read.
package events

import (
	"slices"
	"sync"
)

// A Feed belongs to one read in one session. Callers share the Feed.
type Feed[T any] struct {
	listen func(func(T)) func()
	mu     sync.Mutex
	active *registration[T]
}

// Each source registration owns its subscribers. A queued event from a closed
// registration therefore cannot reach subscribers on a later registration.
type registration[T any] struct {
	subscribers []*subscriber[T]
	ready       chan struct{}
	stop        func()
}

type subscriber[T any] struct {
	receive func(T)
}

// New creates an idle feed. On the first subscription, listen registers the
// supplied callback and returns the function that releases that registration.
func New[T any](listen func(func(T)) func()) *Feed[T] {
	return &Feed[T]{listen: listen}
}

// Subscribe registers receive and returns an idempotent unsubscribe function.
// Delivery is synchronous with the source. An invocation already dispatched
// may finish after unsubscribe. The last caller releases the source listener.
func (f *Feed[T]) Subscribe(receive func(T)) func() {
	sub := &subscriber[T]{receive: receive}
	f.mu.Lock()
	current := f.active
	first := current == nil
	if first {
		current = &registration[T]{ready: make(chan struct{})}
		f.active = current
	}
	current.subscribers = append(current.subscribers, sub)
	f.mu.Unlock()

	if first {
		// A source may deliver during registration. At that point it is
		// listening, and a callback may itself subscribe to the same feed.
		ready := sync.OnceFunc(func() { close(current.ready) })
		current.stop = f.listen(func(event T) {
			ready()
			f.deliver(current, event)
		})
		ready()
	} else {
		<-current.ready
	}
	return sync.OnceFunc(func() { f.unsubscribe(current, sub) })
}

func (f *Feed[T]) deliver(current *registration[T], event T) {
	f.mu.Lock()
	subs := slices.Clone(current.subscribers)
	f.mu.Unlock()
	for _, sub := range subs {
		f.mu.Lock()
		receive := sub.receive
		f.mu.Unlock()
		if receive != nil {
			receive(event)
		}
	}
}

func (f *Feed[T]) unsubscribe(current *registration[T], sub *subscriber[T]) {
	f.mu.Lock()
	sub.receive = nil
	i := slices.Index(current.subscribers, sub)
	current.subscribers = slices.Delete(current.subscribers, i, i+1)
	if len(current.subscribers) != 0 {
		f.mu.Unlock()
		return
	}
	f.active = nil
	stop := current.stop
	current.stop = nil
	f.mu.Unlock()
	stop()
}
