package client

import (
	"context"
	"sync"
)

// Flight runs one attempt at a time and gives its result, success or failure,
// to every caller that asks before it ends: callers waiting on an unreachable
// DSM fail together, instead of each sitting out a timeout of its own. A
// caller that asks later starts a new attempt, so a failure is never cached;
// an attempt that keeps its value first checks that an earlier one did not.
// The zero value is ready to use.
type Flight[T any] struct {
	mu      sync.Mutex
	current *attempt[T]
}

type attempt[T any] struct {
	done  chan struct{}
	value T
	err   error
}

// Do joins the attempt in progress, or starts one that runs run. When ctx ends
// first, Do returns ctx's error and the attempt goes on for the others: run's
// context carries ctx's values but not its end, so run must bound itself.
func (f *Flight[T]) Do(ctx context.Context, run func(context.Context) (T, error)) (T, error) {
	var none T

	if err := ctx.Err(); err != nil {
		return none, err
	}

	f.mu.Lock()

	a := f.current
	if a == nil {
		a = &attempt[T]{done: make(chan struct{})}
		f.current = a

		go f.run(context.WithoutCancel(ctx), a, run)
	}

	f.mu.Unlock()

	select {
	case <-a.done:
		return a.value, a.err
	case <-ctx.Done():
		return none, ctx.Err()
	}
}

func (f *Flight[T]) run(ctx context.Context, a *attempt[T], run func(context.Context) (T, error)) {
	defer func() {
		f.mu.Lock()
		if f.current == a {
			f.current = nil
		}
		f.mu.Unlock()

		close(a.done)
	}()

	a.value, a.err = run(ctx)
}

// Forget makes the next Do start a new attempt even while one is in progress,
// whose callers still get its result.
func (f *Flight[T]) Forget() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.current = nil
}

// Wait returns when no attempt is in progress, or with ctx's error when ctx
// ends first.
func (f *Flight[T]) Wait(ctx context.Context) error {
	f.mu.Lock()
	a := f.current
	f.mu.Unlock()

	if a == nil {
		return nil
	}

	select {
	case <-a.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
