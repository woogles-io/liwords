package safego

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// syncBuffer is a bytes.Buffer that the goroutine under test can write while
// the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitFor(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
	}
}

func TestGoRecoversAndReports(t *testing.T) {
	var out syncBuffer
	l := zerolog.New(&out).With().Str("gameID", "g1").Logger()
	ctx := l.WithContext(context.Background())

	before := Panics()
	var deferred bool
	got := make(chan any, 1)
	Go(ctx, "test-goroutine", func() {
		defer func() { deferred = true }()
		panic("boom")
	}, func(r any) { got <- r })

	select {
	case r := <-got:
		if r != "boom" {
			t.Fatalf("onPanic got %v, want boom", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("onPanic was not called")
	}
	if !deferred {
		t.Error("f's defer did not run")
	}
	if n := Panics() - before; n != 1 {
		t.Errorf("Panics() rose by %d, want 1", n)
	}
	logged := out.String()
	for _, want := range []string{
		`"message":"recovered-panic-in-goroutine"`, `"goroutine":"test-goroutine"`,
		`"panic":"boom"`, `"gameID":"g1"`, `"stack":"goroutine `,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("log %s lacks %s", logged, want)
		}
	}
}

func TestGoRunsFWithoutPanic(t *testing.T) {
	before := Panics()
	done := make(chan struct{})
	Go(context.Background(), "fine", func() { close(done) }, func(any) {
		t.Error("onPanic called without a panic")
	})
	waitFor(t, done)
	if Panics() != before {
		t.Error("Panics() rose without a panic")
	}
}

// Without a logger on ctx, zerolog.Ctx returns a disabled logger; the panic
// must still be recovered (and goes to the global logger instead).
func TestGoWithoutLoggerStillRecovers(t *testing.T) {
	if logger(context.Background()).GetLevel() == zerolog.Disabled {
		t.Fatal("fell back to a disabled logger")
	}
	done := make(chan struct{})
	Go(context.Background(), "no-logger", func() { panic("boom") }, func(any) { close(done) })
	waitFor(t, done)
}
