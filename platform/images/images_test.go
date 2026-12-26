package images

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTurn(t *testing.T) {
	var in, most atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			done, err := Turn(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			defer done()
			n := in.Add(1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(time.Millisecond)
			in.Add(-1)
		})
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Errorf("%d a la vez", most.Load())
	}

	// Quien se va mientras espera no se queda con el turno.
	done, err := Turn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if d, err := Turn(ctx); !errors.Is(err, context.DeadlineExceeded) || d != nil {
		t.Fatalf("no espera: %v", err)
	}
	done()
	if d, err := Turn(ctx); err == nil || d != nil {
		t.Fatal("da el turno a quien ya se ha ido")
	}
	if done, err = Turn(t.Context()); err != nil {
		t.Fatal(err)
	}
	done()
}
