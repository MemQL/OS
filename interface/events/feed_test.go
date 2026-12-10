package events_test

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/events"
)

// A controllable source. Each registration has its own release handle.
type source struct {
	listeners []func(int)
	stops     int
}

func (s *source) listen(receive func(int)) func() {
	index := len(s.listeners)
	s.listeners = append(s.listeners, receive)
	return func() {
		s.listeners[index] = nil
		s.stops++
	}
}

func (s *source) emit(value int) {
	for _, receive := range s.listeners {
		if receive != nil {
			receive(value)
		}
	}
}

func TestCallersShareListenerUntilLastUnsubscribe(t *testing.T) {
	var src source
	feed := events.New(src.listen)
	var first, second []int
	leaveFirst := feed.Subscribe(func(v int) { first = append(first, v) })
	leaveSecond := feed.Subscribe(func(v int) { second = append(second, v) })
	if opens := len(src.listeners); opens != 1 {
		t.Errorf("two callers opened %d listeners, want 1", opens)
	}

	src.emit(1)
	leaveFirst()
	leaveFirst()
	if src.stops != 0 {
		t.Errorf("released the source while the second caller was listening")
	}
	src.emit(2)
	leaveSecond()
	leaveSecond()
	src.emit(3)
	if src.stops != 1 || src.listeners[0] != nil {
		t.Errorf("final cleanup: stops=%d, want exactly one release and no listener", src.stops)
	}
	if !slices.Equal(first, []int{1}) || !slices.Equal(second, []int{1, 2}) {
		t.Fatalf("received first=%v second=%v", first, second)
	}
}

func TestOldDeliveryCannotReachReopenedFeed(t *testing.T) {
	var src source
	feed := events.New(src.listen)
	var old, fresh []int
	leave := feed.Subscribe(func(v int) { old = append(old, v) })
	queued := src.listeners[0]
	leave()
	release := feed.Subscribe(func(v int) { fresh = append(fresh, v) })
	defer release()

	leave() // A retained old handle cannot release the new listener.
	queued(1)
	src.emit(2)
	if len(old) != 0 || !slices.Equal(fresh, []int{2}) {
		t.Fatalf("old caller received %v, reopened caller received %v", old, fresh)
	}
}

func TestImmediateDeliveryAndUnsubscribeFromCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		feed := events.New(func(receive func(int)) func() {
			stop := src.listen(receive)
			receive(1)
			return stop
		})
		var received, joined []int
		var leave, leavePeer func()
		leave = feed.Subscribe(func(v int) {
			received = append(received, v)
			if v == 1 {
				leavePeer = feed.Subscribe(func(n int) { joined = append(joined, n) })
			}
			if v == 2 {
				leave()
			}
		})
		src.emit(2)
		src.emit(3)
		leavePeer()
		if src.stops != 1 || !slices.Equal(received, []int{1, 2}) || !slices.Equal(joined, []int{2, 3}) {
			t.Fatalf("stops=%d received=%v joined=%v", src.stops, received, joined)
		}
	})
}

func TestUnsubscribeDuringDelivery(t *testing.T) {
	var src source
	feed := events.New(src.listen)
	started := make(chan struct{})
	finish := make(chan struct{})
	leaveFirst := feed.Subscribe(func(int) {
		close(started)
		<-finish
	})
	var received []int
	leaveSecond := feed.Subscribe(func(v int) { received = append(received, v) })

	emit := src.listeners[0]
	done := make(chan struct{})
	go func() {
		emit(1)
		close(done)
	}()
	<-started
	leaveSecond()
	leaveFirst()
	close(finish)
	<-done
	if len(received) != 0 || src.stops != 1 {
		t.Fatalf("second caller received %v, source stopped %d times", received, src.stops)
	}
}

func TestConcurrentCallersShareOneListener(t *testing.T) {
	var opens, stops atomic.Int32
	feed := events.New(func(func(int)) func() {
		opens.Add(1)
		return func() { stops.Add(1) }
	})
	const callers = 32
	var releases [callers]func()
	var group sync.WaitGroup
	for i := range releases {
		group.Go(func() { releases[i] = feed.Subscribe(func(int) {}) })
	}
	group.Wait()
	for _, release := range releases {
		group.Go(release)
		group.Go(release)
	}
	group.Wait()
	if opens.Load() != 1 || stops.Load() != 1 {
		t.Fatalf("opens=%d stops=%d, want 1 each", opens.Load(), stops.Load())
	}
}

func TestJoiningCallerWaitsForSourceRegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attach := make(chan struct{})
		var src source
		feed := events.New(func(receive func(int)) func() {
			<-attach
			return src.listen(receive)
		})
		first, second := make(chan func(), 1), make(chan func(), 1)
		var received []int
		go func() { first <- feed.Subscribe(func(int) {}) }()
		synctest.Wait()
		go func() {
			second <- feed.Subscribe(func(v int) { received = append(received, v) })
		}()
		synctest.Wait()
		if len(second) != 0 {
			t.Error("second subscription returned before its source listener existed")
		}
		close(attach)
		leaveFirst, leaveSecond := <-first, <-second
		src.emit(1)
		leaveFirst()
		leaveSecond()
		if !slices.Equal(received, []int{1}) || len(src.listeners) != 1 || src.stops != 1 {
			t.Fatalf("received=%v source opens=%d stops=%d", received, len(src.listeners), src.stops)
		}
	})
}
