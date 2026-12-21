package game

import (
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog/log"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordbridge"
)

// Progress is how far a live game has got, as ongoing_games keeps it for the
// listings (correspondence lists, league cross-tables, a player's season
// games, and any live view that wants it): written by every save
// (ongoingParams), so it can't drift from the game.
type Progress struct {
	// Scores are each player's cumulative score as of their last event, in
	// the history's player order.
	Scores [2]int32
	// TilesPlayed is the tiles each player has on the board. A phony taken
	// off takes its tiles back.
	TilesPlayed [2]int32
	// TilesUnplayed is every tile of the distribution not on the board: the
	// bag and both racks.
	TilesUnplayed int32
}

// ProgressFromEvents is a live game's progress from its events.
func ProgressFromEvents(events []*macondopb.GameEvent, dist *tilemapping.LetterDistribution) Progress {
	var p Progress
	var found [2]bool
	for i := len(events) - 1; i >= 0 && !(found[0] && found[1]); i-- {
		if pi := events[i].PlayerIndex; pi < 2 && !found[pi] {
			p.Scores[pi], found[pi] = events[i].Cumulative, true
		}
	}
	p.TilesPlayed = tilesPlayedByPlayer(events, dist.TileMapping())
	p.TilesUnplayed = int32(dist.NumTotalLetters()) - p.TilesPlayed[0] - p.TilesPlayed[1]
	return p
}

// ProgressFromTurns is ProgressFromEvents for a game's turn rows
// (turn_events), for a listing whose ongoing row doesn't have its progress
// yet. Without a distribution only the scores are filled in.
func ProgressFromTurns(rows [][]byte, dist *tilemapping.LetterDistribution) (Progress, error) {
	events, err := xwordbridge.DecodeTurns(rows)
	if err != nil {
		return Progress{}, fmt.Errorf("progress: %w", err)
	}
	if dist == nil {
		var p Progress
		var found [2]bool
		for i := len(events) - 1; i >= 0 && !(found[0] && found[1]); i-- {
			if pi := events[i].PlayerIndex; pi < 2 && !found[pi] {
				p.Scores[pi], found[pi] = events[i].Cumulative, true
			}
		}
		return p, nil
	}
	return ProgressFromEvents(events, dist), nil
}

// LiveProgress is a listed live game's progress: its ongoing row's, or, for
// a row without it yet (before its first save since the columns, or the
// fill), computed from its turn rows. dist is only loaded for the fallback,
// and only when tiles are wanted; nil wants scores alone.
func LiveProgress(score0, score1 pgtype.Int4, tilesPlayed0, tilesPlayed1, tilesUnplayed pgtype.Int2,
	turns [][]byte, dist func() (*tilemapping.LetterDistribution, error)) (Progress, bool) {
	if score0.Valid && score1.Valid {
		return Progress{
			Scores:        [2]int32{score0.Int32, score1.Int32},
			TilesPlayed:   [2]int32{int32(tilesPlayed0.Int16), int32(tilesPlayed1.Int16)},
			TilesUnplayed: int32(tilesUnplayed.Int16),
		}, tilesUnplayed.Valid
	}
	var d *tilemapping.LetterDistribution
	if dist != nil {
		var err error
		if d, err = dist(); err != nil {
			log.Warn().Err(err).Msg("live-progress-distribution")
			d = nil
		}
	}
	p, err := ProgressFromTurns(turns, d)
	if err != nil {
		log.Warn().Err(err).Msg("live-progress-turns")
		return Progress{}, false
	}
	return p, d != nil
}

// tilesPlayedByPlayer counts the tiles each player has on the board, from a
// game's events. A phony taken off the board takes its tiles back.
func tilesPlayedByPlayer(events []*macondopb.GameEvent, tm *tilemapping.TileMapping) [2]int32 {
	var counts, lastPlay [2]int32
	for _, evt := range events {
		p := evt.PlayerIndex
		if p > 1 {
			continue
		}
		switch evt.Type {
		case macondopb.GameEvent_TILE_PLACEMENT_MOVE:
			mls, err := tilemapping.ToMachineLetters(evt.PlayedTiles, tm)
			if err != nil {
				continue
			}
			n := int32(0)
			for _, ml := range mls {
				if ml != 0 {
					n++
				}
			}
			counts[p] += n
			lastPlay[p] = n
		case macondopb.GameEvent_PHONY_TILES_RETURNED:
			counts[p] -= lastPlay[p]
			lastPlay[p] = 0
		}
	}
	return counts
}
