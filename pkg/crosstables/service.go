package crosstables

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/apiserver"
	pb "github.com/woogles-io/liwords/rpc/api/proto/crosstables_service"
)

// Service is cross-tables through Woogles, for Woogles' own pages: Analysis
// Boards up to Macondo v1.0.5 read annotated games and their lists here.
// Later boards read cross-tables themselves (its API and its GCGs answer
// any site), so this can go once no pinned board asks here. It reads only annotated games and their lists, and keeps
// them a while (Client); the API's rate limits guard it (ratelimit's
// cross-tables bucket).
type Service struct {
	client *Client
}

func NewService(client *Client) *Service {
	return &Service{client: client}
}

func (s *Service) GetAnnotatedGame(ctx context.Context, req *connect.Request[pb.GetAnnotatedGameRequest],
) (*connect.Response[pb.AnnotatedGame], error) {
	if req.Msg.Id <= 0 {
		return nil, apiserver.InvalidArg("a game's number on cross-tables is a positive number")
	}
	g, err := s.client.Game(ctx, int(req.Msg.Id))
	if errors.Is(err, ErrNotFound) {
		return nil, apiserver.NotFound("cross-tables has no annotated game " + strconv.Itoa(int(req.Msg.Id)))
	}
	if err != nil {
		log.Ctx(ctx).Err(err).Int32("id", req.Msg.Id).Msg("crosstables-game")
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	return connect.NewResponse(&pb.AnnotatedGame{
		Id:          int32(g.ID),
		Gcg:         g.GCG,
		Lexicon:     g.Lexicon,
		PlayerNames: g.Players[:],
	}), nil
}

// The longest player name or lexicon a list is asked for.
const maxQuery = 64

func (s *Service) ListAnnotatedGames(ctx context.Context, req *connect.Request[pb.ListAnnotatedGamesRequest],
) (*connect.Response[pb.ListAnnotatedGamesResponse], error) {
	player, lexicon := strings.TrimSpace(req.Msg.Player), strings.TrimSpace(req.Msg.Lexicon)
	if len(player) > maxQuery || len(lexicon) > maxQuery {
		return nil, apiserver.InvalidArg("the player's name or the lexicon is too long")
	}
	l, err := s.client.AnnotatedGames(ctx, player, lexicon, int(req.Msg.Page))
	if err != nil {
		log.Ctx(ctx).Err(err).Str("player", player).Msg("crosstables-list")
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	out := &pb.ListAnnotatedGamesResponse{Page: int32(l.Page), Pages: int32(l.Pages)}
	for _, g := range l.Games {
		out.Games = append(out.Games, &pb.ListedGame{
			Id:          int32(g.ID),
			Lexicon:     g.Lexicon,
			PlayerNames: g.Players[:],
			Bingos:      g.Bingos,
			Video:       g.Video,
		})
	}
	return connect.NewResponse(out), nil
}
