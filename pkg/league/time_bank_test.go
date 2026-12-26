package league

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	leaguepb "github.com/woogles-io/liwords/rpc/api/proto/league_service"
)

const (
	bankMinutes = 4320
	bankMs      = int64(bankMinutes) * 60_000
	hourMs      = int64(3_600_000)
)

type bankGame struct {
	id      string
	players [2]int32
	bank    [2]int64
}

// startedSeason is a season with a started game for every pair of players,
// each with a time bank, and the service to manage it with.
func startedSeason(t *testing.T) (context.Context, *stores.Stores, *LeagueService, uuid.UUID) {
	is := is.New(t)
	ctx, allStores, cfg, ch, _ := setupSeasonStartGames(t)
	leagueID, seasonID, _ := seasonToStart(t, ctx, allStores.LeagueStore)
	creator := &realGameCreator{stores: allStores, cfg: cfg, eventChan: ch}
	ssm := NewSeasonStartManager(allStores.LeagueStore, allStores, cfg, creator)
	_, err := ssm.CreateGamesForSeason(ctx, leagueID, seasonID, &pb.LeagueSettings{
		Lexicon: "CSW21", Variant: "classic", ChallengeRule: pb.ChallengeRule_ChallengeRule_FIVE_POINT,
		TimeControl: &pb.TimeControl{IncrementSeconds: 28800, TimeBankMinutes: bankMinutes},
	}, 0, 1000)
	is.NoErr(err)
	ls := NewLeagueService(allStores.LeagueStore, allStores.UserStore, cfg, allStores.Queries, allStores, creator)
	return ctx, allStores, ls, seasonID
}

// bankGames is every live game's time banks, by game.
func bankGames(t *testing.T, ctx context.Context, s *stores.Stores) map[string]bankGame {
	t.Helper()
	is := is.New(t)
	rows, err := s.DBPool.Query(ctx, `SELECT game_uuid, player0_id, player1_id,
		(timers->'tb'->0)::bigint, (timers->'tb'->1)::bigint FROM ongoing_games`)
	is.NoErr(err)
	defer rows.Close()
	games := map[string]bankGame{}
	for rows.Next() {
		var g bankGame
		is.NoErr(rows.Scan(&g.id, &g.players[0], &g.players[1], &g.bank[0], &g.bank[1]))
		games[g.id] = g
	}
	is.NoErr(rows.Err())
	return games
}

func asUser(ctx context.Context, n string) context.Context {
	return apiserver.PlaceInContext(ctx, &entity.Session{
		UserUUID: "test-uuid-" + n, Username: "testuser" + n, Expiry: time.Now().Add(time.Hour)})
}

func addTime(ctx context.Context, ls *LeagueService, season, user string, minutes int32,
	scope leaguepb.TimeBankScope) (*leaguepb.AddSeasonTimeBankResponse, error) {
	resp, err := ls.AddSeasonTimeBank(ctx, connect.NewRequest(&leaguepb.AddSeasonTimeBankRequest{
		SeasonId: season, UserId: user, AdditionalMinutes: minutes, Scope: scope}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// A league manager adds time to everyone, to one player whichever seat they
// have, or to that player and their opponents; and only in that season.
func TestAddSeasonTimeBank(t *testing.T) {
	is := is.New(t)
	ctx, allStores, ls, seasonID := startedSeason(t)
	season := seasonID.String()
	const (
		all    = leaguepb.TimeBankScope_TIMEBANK_SCOPE_ALL_PLAYERS
		single = leaguepb.TimeBankScope_TIMEBANK_SCOPE_SINGLE_PLAYER
		both   = leaguepb.TimeBankScope_TIMEBANK_SCOPE_PLAYER_AND_OPPONENT
	)

	start := bankGames(t, ctx, allStores)
	is.Equal(len(start), startPlayers*(startPlayers-1)/2)

	// One game, without the player below, is another season's; and the player
	// has both seats, in different games.
	const target = int32(2)
	var other, first, second string
	for id, g := range start {
		is.Equal(g.bank, [2]int64{bankMs, bankMs})
		switch target {
		case g.players[0]:
			first = id
		case g.players[1]:
			second = id
		default:
			other = id
		}
	}
	is.True(other != "")
	if first == "" || second == "" {
		id := first + second
		_, err := allStores.DBPool.Exec(ctx, `UPDATE ongoing_games
			SET player0_id = player1_id, player1_id = player0_id WHERE game_uuid = $1`, id)
		is.NoErr(err)
	}
	_, err := allStores.DBPool.Exec(ctx, `UPDATE ongoing_games SET season_id = $2 WHERE game_uuid = $1`,
		other, uuid.New())
	is.NoErr(err)

	// Only league managers may, and the request must make sense.
	code := func(err error) connect.Code { return connect.CodeOf(err) }
	_, err = addTime(ctx, ls, season, "", 60, all)
	is.Equal(code(err), connect.CodeUnauthenticated)
	_, err = addTime(asUser(ctx, "1"), ls, season, "", 60, all)
	is.Equal(code(err), connect.CodePermissionDenied)

	is.NoErr(allStores.Queries.AssignRole(ctx, models.AssignRoleParams{
		Username: "testuser1", RoleName: string(rbac.Manager)}))
	manager := asUser(ctx, "1")
	for _, bad := range []struct {
		season, user string
		minutes      int32
		scope        leaguepb.TimeBankScope
	}{
		{"", "", 60, all},
		{"nonsense", "", 60, all},
		{uuid.NewString(), "", 60, all}, // no such season
		{season, "", 0, all},
		{season, "", -60, all},
		{season, "", 60, single}, // whose?
		{season, "", 60, both},
		{season, "nobody", 60, single},
		{season, "", 60, leaguepb.TimeBankScope(99)},
	} {
		_, err = addTime(manager, ls, bad.season, bad.user, bad.minutes, bad.scope)
		is.Equal(code(err), connect.CodeInvalidArgument)
	}

	want := bankGames(t, ctx, allStores)
	for _, g := range want {
		is.Equal(g.bank, [2]int64{bankMs, bankMs}) // nothing was added so far
	}
	check := func(user string, scope leaguepb.TimeBankScope, gets func(g bankGame, seat int) bool) {
		t.Helper()
		updated := 0
		for id, g := range want {
			if id == other {
				continue
			}
			got := false
			for seat := range g.bank {
				if gets(g, seat) {
					g.bank[seat] += hourMs
					got = true
				}
			}
			if got {
				updated++
			}
			want[id] = g
		}
		resp, err := addTime(manager, ls, season, user, 60, scope)
		is.NoErr(err)
		is.True(resp.Success)
		is.Equal(int(resp.GamesUpdated), updated)
		is.Equal(bankGames(t, ctx, allStores), want)
	}
	check("", all, func(bankGame, int) bool { return true })
	check("test-uuid-2", single, func(g bankGame, seat int) bool { return g.players[seat] == target })
	check("test-uuid-2", both, func(g bankGame, _ int) bool { return g.players[0] == target || g.players[1] == target })
}

// Time added while a move is being made waits for it, and neither undoes the
// other.
func TestAddTimeBankDuringAMove(t *testing.T) {
	is := is.New(t)
	ctx, allStores, ls, seasonID := startedSeason(t)
	is.NoErr(allStores.Queries.AssignRole(ctx, models.AssignRoleParams{
		Username: "testuser1", RoleName: string(rbac.Manager)}))
	ids, err := allStores.Queries.ListTimeBankGames(ctx, models.ListTimeBankGamesParams{
		SeasonID: pgtype.UUID{Bytes: seasonID, Valid: true}})
	is.NoErr(err)
	gid := ids[0]

	// The move: it has loaded the game, and will spend a minute of the bank.
	lock, err := allStores.GameStore.LockGame(ctx, gid)
	is.NoErr(err)
	defer lock.Unlock(ctx)
	g, err := allStores.GameStore.Get(ctx, gid)
	is.NoErr(err)

	type result struct {
		resp *leaguepb.AddSeasonTimeBankResponse
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := addTime(asUser(ctx, "1"), ls, seasonID.String(), "", 60,
			leaguepb.TimeBankScope_TIMEBANK_SCOPE_ALL_PLAYERS)
		done <- result{resp, err}
	}()
	select {
	case <-done:
		t.Fatal("added time to a game while a move held it")
	case <-time.After(300 * time.Millisecond):
	}

	g.Timers.TimeBank[0] -= 60_000
	is.NoErr(allStores.GameStore.Set(ctx, g))
	lock.Unlock(ctx)

	r := <-done
	is.NoErr(r.err)
	is.True(r.resp.Success)
	is.Equal(int(r.resp.GamesUpdated), len(ids))
	is.Equal(bankGames(t, ctx, allStores)[gid].bank, [2]int64{bankMs - 60_000 + hourMs, bankMs + hourMs})
}

// A game that stays locked is reported, and the others still get their time.
func TestAddTimeBankReportsAStuckGame(t *testing.T) {
	is := is.New(t)
	ctx, allStores, ls, seasonID := startedSeason(t)
	ids, err := allStores.Queries.ListTimeBankGames(ctx, models.ListTimeBankGamesParams{
		SeasonID: pgtype.UUID{Bytes: seasonID, Valid: true}})
	is.NoErr(err)
	stuck := ids[len(ids)-1]
	lock, err := allStores.GameStore.LockGame(ctx, stuck)
	is.NoErr(err)
	defer lock.Unlock(ctx)

	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	updated, failed := ls.addTimeBank(short, ids, 0, hourMs)
	is.Equal(updated, len(ids)-1)
	is.Equal(strings.Join(failed, " "), stuck)
	for id, g := range bankGames(t, ctx, allStores) {
		want := bankMs + hourMs
		if id == stuck {
			want = bankMs
		}
		is.Equal(g.bank, [2]int64{want, want})
	}
}
