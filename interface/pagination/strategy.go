package pagination

import "context"

// Strategy determines what requests the next page. Next always accepts an
// explicit request, including a retry after a failed read.
type Strategy uint8

const (
	Explicit Strategy = iota // Only an explicit request loads another page.
	OnScroll                 // A visible end can also request the next page.
)

// ObserveEnd reports whether the end of the supplied snapshot is visible to
// an active caller. Pass the snapshot whose end was actually observed. After
// a page arrives, observe the new end before requesting another. A failed
// read waits for an explicit retry via Next.
func (p *Pager[T, ID]) ObserveEnd(ctx context.Context, strategy Strategy, view Snapshot[T], visible bool) <-chan struct{} {
	if strategy != OnScroll || !visible || view.end == nil || view.Err != nil || ctx.Err() != nil {
		return completed
	}
	return p.load(ctx, false, view.end)
}

var completed = func() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}()
