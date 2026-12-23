package game

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// Whether saves still write a game's history to games.history, the bytea.
//
// The bytea is no longer read for anything a game needs: a live game and a
// finished one not yet archived load from their turn rows, an archived one
// from S3. It is written until the config setting config:history-bytea is
// "off" -- a setting, not a deploy, so that every server already tolerates a
// game without a bytea before any game lacks one. Turning it back "on" makes
// the next save of each game write it again. Once it has been off a while,
// the column is dropped.

// HistoryByteaSetting reads config:history-bytea: "on", "off", or "" when it
// was never set (on). The config store implements it.
type HistoryByteaSetting interface {
	HistoryByteaSetting(ctx context.Context) (string, error)
}

const historyByteaTTL = 5 * time.Second

type historyByteaCache struct {
	sync.Mutex
	src     HistoryByteaSetting
	write   bool
	fetched time.Time
}

// SetHistoryByteaSetting sets where whether to write the bytea is read from.
// Without it (tests, tools) the bytea is written.
func (s *DBStore) SetHistoryByteaSetting(src HistoryByteaSetting) {
	s.historyBytea.Lock()
	defer s.historyBytea.Unlock()
	s.historyBytea.src, s.historyBytea.fetched = src, time.Time{}
}

// writeHistoryBytea is whether a save writes the history bytea, read from
// the setting at most every few seconds. If the setting can't be read, the
// last value is kept; before any, the bytea is written.
func (s *DBStore) writeHistoryBytea(ctx context.Context) bool {
	c := &s.historyBytea
	c.Lock()
	defer c.Unlock()
	if c.src == nil {
		return true
	}
	if c.fetched.IsZero() {
		c.write = true // until it is read
	}
	if time.Since(c.fetched) >= historyByteaTTL {
		v, err := c.src.HistoryByteaSetting(ctx)
		if err != nil {
			// Kept as it was; tried again after the TTL, not on every save.
			log.Err(err).Msg("read-history-bytea-setting")
		} else {
			c.write = v != "off"
		}
		c.fetched = time.Now()
	}
	return c.write
}
