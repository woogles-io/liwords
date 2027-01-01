package game

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/stores/user"
)

// GetNumberOfBotGames counts the user's finished games against the bot that
// started on or after the date, once each.
func TestGetNumberOfBotGames(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer func() {
		ustore.(*user.DBStore).Disconnect()
		gstore.Disconnect()
	}()
	ctx := context.Background()
	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	bot, err := ustore.Get(ctx, "mina") // the query doesn't check it's a bot
	is.NoErr(err)
	other, err := ustore.Get(ctx, "jesse")
	is.NoErr(err)

	addGame := func(id string, opponent uint, createdHoursAgo, updatedHoursAgo, endReason int) {
		for _, p := range []struct{ player, opponent uint }{{cesar.ID, opponent}, {opponent, cesar.ID}} {
			_, err := gstore.dbPool.Exec(ctx, `INSERT INTO game_players (game_uuid, player_id,
				player_index, score, won, game_end_reason, created_at, updated_at, game_type,
				opponent_id, opponent_score) VALUES ($1, $2, 0, 400, true, $3,
				now() - make_interval(hours => $4), now() - make_interval(hours => $5), 0, $6, 300)`,
				id, p.player, endReason, createdHoursAgo, updatedHoursAgo, p.opponent)
			is.NoErr(err)
		}
	}
	addGame("recent", bot.ID, 2, 1, 2)
	addGame("recent2", bot.ID, 5, 5, 2)
	addGame("old", bot.ID, 50, 49, 2)
	// started before the date, finished after it
	addGame("straddles", bot.ID, 30, 10, 2)
	addGame("cancelled", bot.ID, 2, 2, 7)
	addGame("aborted", bot.ID, 2, 2, 5)
	addGame("human", other.ID, 2, 2, 2)

	n, err := models.New(gstore.dbPool).GetNumberOfBotGames(ctx, models.GetNumberOfBotGamesParams{
		BotID:       int32(bot.ID),
		UserID:      int32(cesar.ID),
		CreatedDate: pgtype.Timestamptz{Valid: true, Time: time.Now().Add(-24 * time.Hour)},
	})
	is.NoErr(err)
	is.Equal(n, int64(2))
}
