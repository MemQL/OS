package action_test

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/action"
)

type booking struct {
	room  string
	seats int
}

// The session owns the operation. Each caller only collects the booking fields.
type bookingOperation struct {
	action.Action
	reserve func(booking) error
}

func (op *bookingOperation) submit(request booking) error {
	return op.Run(func() error { return op.reserve(request) })
}

type bookingForm struct {
	*bookingOperation
	fields booking
}

func (form *bookingForm) confirm() error {
	return form.submit(form.fields)
}

type guidedBooking struct {
	*bookingOperation
	room string
}

func (flow *guidedBooking) chooseRoom(room string) { flow.room = room }

func (flow *guidedBooking) confirmSeats(seats int) error {
	return flow.submit(booking{room: flow.room, seats: seats})
}

func TestBookingActionAcrossCallers(t *testing.T) {
	for _, tc := range []struct {
		name        string
		guidedFirst bool
	}{
		{name: "form submits first"},
		{name: "guided flow submits first", guidedFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				want := booking{room: "studio", seats: 3}
				refusal := fmt.Errorf("reserve: %w", rateLimit(6*time.Second))
				finish := make(chan struct{})
				var attempts, confirmed []booking
				reserve := func(request booking) error {
					attempts = append(attempts, request)
					if len(attempts) == 1 {
						<-finish
						return refusal
					}
					confirmed = append(confirmed, request)
					return nil
				}

				operation := &bookingOperation{reserve: reserve}
				form := bookingForm{bookingOperation: operation, fields: want}
				flow := guidedBooking{bookingOperation: operation}
				flow.chooseRoom(want.room)
				first, other := form.confirm, func() error { return flow.confirmSeats(want.seats) }
				if tc.guidedFirst {
					first, other = other, first
				}
				checkState := func(want action.State) {
					t.Helper()
					if f, g := form.State(), flow.State(); f != want || g != want {
						t.Errorf("form state=%+v, guided state=%+v, want both %+v", f, g, want)
					}
				}

				result := make(chan error, 1)
				go func() { result <- first() }()
				synctest.Wait()
				checkState(action.State{Pending: true})
				if err := other(); err != action.ErrBlocked {
					t.Errorf("other caller during submission: got %v, want ErrBlocked", err)
				}
				close(finish)
				if err := <-result; err != refusal {
					t.Fatalf("first caller received %v, want original refusal", err)
				}
				checkState(action.State{RetryAfter: 6 * time.Second})

				time.Sleep(5 * time.Second)
				if err := other(); err != action.ErrBlocked {
					t.Errorf("other caller before retry deadline: got %v, want ErrBlocked", err)
				}
				if !slices.Equal(attempts, []booking{want}) || len(confirmed) != 0 {
					t.Fatalf("before retry: attempts=%v confirmed=%v", attempts, confirmed)
				}

				time.Sleep(time.Second)
				if err := other(); err != nil {
					t.Fatalf("other caller at retry deadline: %v", err)
				}
				checkState(action.State{})
				if !slices.Equal(attempts, []booking{want, want}) || !slices.Equal(confirmed, []booking{want}) {
					t.Fatalf("after retry: attempts=%v confirmed=%v", attempts, confirmed)
				}
			})
		})
	}
}
