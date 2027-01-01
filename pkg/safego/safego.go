// Package safego starts background goroutines that cannot take the process
// down.
//
// Go only recovers a panic in the goroutine that panicked, and liwords has no
// recovery around the goroutines it starts, so a panic in any of them -- a
// shadow comparison, an archive upload -- kills the whole API, games and
// sockets included. Work that runs beside a request rather than as part of it
// should start with Go here instead of the go statement.
package safego

import (
	"context"
	"runtime/debug"
	"sync/atomic"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

var panics atomic.Int64

// Go runs f on a new goroutine. If f panics, the panic is recovered and logged
// at error level as "recovered-panic-in-goroutine", with name, the panic value
// and the stack, on ctx's logger; then onPanic, if not nil, is called with the
// panic value. Defers in f run as the panic unwinds, as usual, so a
// WaitGroup.Done or a mutex unlock deferred in f still happens.
//
// ctx is used only for its logger: put identifying fields such as the game ID
// on that logger. Without one the panic goes to the global logger, because
// zerolog.Ctx would otherwise hand back a disabled logger and the panic would
// vanish. A canceled ctx does not stop f.
//
// onPanic runs outside the recovery, so it must not panic itself.
func Go(ctx context.Context, name string, f func(), onPanic func(recovered any)) {
	go func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			panics.Add(1)
			logger(ctx).Error().
				Str("goroutine", name).
				Interface("panic", r).
				Str("stack", string(debug.Stack())).
				Msg("recovered-panic-in-goroutine")
			if onPanic != nil {
				onPanic(r)
			}
		}()
		f()
	}()
}

func logger(ctx context.Context) *zerolog.Logger {
	l := zerolog.Ctx(ctx)
	if l.GetLevel() == zerolog.Disabled {
		return &log.Logger
	}
	return l
}

// Panics returns how many panics Go has recovered since the process started.
func Panics() int64 {
	return panics.Load()
}
