package client_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Callers that wait for the same attempt share its failure; a later one starts
// a new attempt.
func TestFlightSharesOneAttempt(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var (
			flight client.Flight[int]
			runs   atomic.Int32
			wg     sync.WaitGroup
		)

		failed := errors.New("DSM is away")
		release := make(chan struct{})

		for range 5 {
			wg.Go(func() {
				_, err := flight.Do(t.Context(), func(context.Context) (int, error) {
					runs.Add(1)
					<-release

					return 0, failed
				})
				if !errors.Is(err, failed) {
					t.Errorf("Do = %v, want the attempt's error", err)
				}
			})
		}

		synctest.Wait()
		close(release)
		wg.Wait()

		if n := runs.Load(); n != 1 {
			t.Errorf("%d attempts, want 1", n)
		}

		v, err := flight.Do(t.Context(), func(context.Context) (int, error) { return 7, nil })
		if v != 7 || err != nil {
			t.Errorf("Do after a failure = %d, %v; want a new attempt", v, err)
		}
	})
}

// The caller that started an attempt can leave without failing the others, and
// the attempt sees the values of its context but not its end.
func TestFlightOutlivesItsFirstCaller(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		type key struct{}

		var flight client.Flight[string]

		release := make(chan struct{})
		run := func(ctx context.Context) (string, error) {
			<-release

			value, _ := ctx.Value(key{}).(string)

			return value, ctx.Err()
		}

		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "kept"))
		first := make(chan error, 1)

		go func() {
			_, err := flight.Do(ctx, run)
			first <- err
		}()

		synctest.Wait()

		second := make(chan struct{})

		go func() {
			defer close(second)

			if v, err := flight.Do(t.Context(), run); v != "kept" || err != nil {
				t.Errorf("the second caller got %q, %v", v, err)
			}
		}()

		synctest.Wait()
		cancel()

		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Errorf("the cancelled caller got %v", err)
		}

		if err := flight.Wait(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Wait with an ended context = %v", err)
		}

		close(release)
		<-second

		if err := flight.Wait(t.Context()); err != nil {
			t.Errorf("Wait with nothing in progress = %v", err)
		}
	})
}

// After Forget a caller starts an attempt of its own, although one is still in
// progress.
func TestFlightForget(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var flight client.Flight[int]

		release := make(chan struct{})
		done := make(chan struct{})

		go func() {
			defer close(done)

			if v, err := flight.Do(t.Context(), func(context.Context) (int, error) {
				<-release
				return 1, nil
			}); v != 1 || err != nil {
				t.Errorf("the forgotten attempt gave %d, %v", v, err)
			}
		}()

		synctest.Wait()
		flight.Forget()

		if v, err := flight.Do(t.Context(), func(context.Context) (int, error) { return 2, nil }); v != 2 || err != nil {
			t.Errorf("Do after Forget = %d, %v; want a new attempt", v, err)
		}

		close(release)
		<-done
	})
}
