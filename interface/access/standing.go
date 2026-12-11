package access

import "context"

// Standing is the trusted authority's answer for this exact sign-in.
// Revision identifies effective access while active. SignedOut is terminal.
type Standing struct {
	Revision  string
	SignedOut bool
}

// CheckStanding records the check's order before calling read. Among active
// replies, the newest successful check by start order wins. An older active
// reply is ignored even when the newer reply confirmed the same revision.
// Read errors leave the last confirmed revision in place. A confirmed sign-out
// always retires this sign-in. The returned error belongs to this check.
func (s *Session) CheckStanding(ctx context.Context, read func(context.Context) (Standing, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.cancel == nil {
		s.mu.Unlock()
		return context.Canceled
	}
	s.checksStarted++
	order := s.checksStarted
	s.mu.Unlock()

	answer, err := read(ctx)
	if err != nil {
		return err
	}
	if answer.SignedOut {
		s.SignOut()
		return nil
	}
	done := ctx.Done()
	s.mu.Lock()
	select {
	case <-done:
		s.mu.Unlock()
		return ctx.Err()
	default:
	}
	defer s.mu.Unlock()
	if s.cancel == nil {
		return context.Canceled
	}
	if order > s.checksThrough {
		s.checksThrough = order
		s.setPermissionsLocked(answer.Revision)
	}
	return nil
}
