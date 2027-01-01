package broadcasts

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/broadcast_service"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// originSubmitted is the origin of a broadcast game that its annotator
// submitted, and which must outlive its place in the broadcast.
const originSubmitted = "submitted"

const (
	reasonPlayers  = "The players aren't those the feed has at this table."
	reasonNoResult = "The feed has no result for this table yet."
	reasonTaken    = "This table already has an annotation."
)

// scoreMargin is how far each score of an annotation can be from the feed's
// without a director having to look: a miscounted play, a wrong rack deduction
// or an overtime penalty makes them differ.
const scoreMargin = 20

// closeResult tells if two results have the same winner and about the same scores.
func closeResult(a1, a2, b1, b2 int) bool {
	return cmp.Compare(a1, a2) == cmp.Compare(b1, b2) &&
		max(a1-b1, b1-a1) <= scoreMargin && max(a2-b2, b2-a2) <= scoreMargin
}

// playerKey tells if two names are of the same player: "Nwali, Enoch" is
// "Enoch Nwali", with or without accents.
func playerKey(name string) string {
	plain := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFD.String(name))
	words := strings.FieldsFunc(plain, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	sort.Strings(words)
	return strings.Join(words, " ")
}

// fit is how an annotation compares with a table of the feed.
type fit struct {
	// The feed's names, the player who goes first in the annotation first.
	player1, player2 string
	samePlayers      bool
	// Why a director has to look at it, or "".
	reason string
	// How its score differs from the feed's, or "". A small difference isn't a
	// reason by itself.
	scoreDiff string
}

// compareGame compares an annotation with a table of the feed. The feed may
// not know who went first, so the players can be either way round.
func compareGame(doc *ipc.GameDocument, p RoundPairing) fit {
	n1, n2 := docPlayerNames(doc)
	a1, a2 := playerKey(n1), playerKey(n2)
	f1, f2 := playerKey(p.Player1Name), playerKey(p.Player2Name)
	var s1, s2 int
	if len(doc.CurrentScores) >= 2 {
		s1, s2 = int(doc.CurrentScores[0]), int(doc.CurrentScores[1])
	}
	straight := a1 != "" && a2 != "" && a1 == f1 && a2 == f2
	crossed := a1 != "" && a2 != "" && a1 == f2 && a2 == f1

	swap := crossed && !straight
	if !straight && !crossed {
		// One name, or else the result, tells who is who.
		one, other := a1 == f1 || a2 == f2, a1 == f2 || a2 == f1
		if one != other {
			swap = other
		} else {
			swap = s1 == p.Player2Score && s2 == p.Player1Score && s1 != s2
		}
	}
	r := fit{player1: p.Player1Name, player2: p.Player2Name, samePlayers: straight || crossed}
	want1, want2 := p.Player1Score, p.Player2Score
	if swap {
		r.player1, r.player2 = r.player2, r.player1
		want1, want2 = want2, want1
	}
	switch {
	case !r.samePlayers:
		r.reason = reasonPlayers
	case !p.Finalized:
		r.reason = reasonNoResult
	case s1 != want1 || s2 != want2:
		r.scoreDiff = fmt.Sprintf("The feed has the result as %d–%d, but the annotation ends %d–%d.", want1, want2, s1, s2)
		if !closeResult(s1, s2, want1, want2) {
			r.reason = r.scoreDiff
		}
	}
	return r
}

// pairingAt is the pairing the feed has at a table.
func pairingAt(feed *parsedFeed, division string, round, table int32) (RoundPairing, error) {
	fd := feed.division(division)
	if fd == nil {
		return RoundPairing{}, apiserver.InvalidArg("the broadcast's feed doesn't have that division")
	}
	for _, p := range GetRoundPairings(fd, int(round)) {
		if p.TableNumber == int(table) {
			return p, nil
		}
	}
	return RoundPairing{}, apiserver.InvalidArg("the broadcast's feed doesn't have that table")
}

// ownGame gives an annotated game of the user, and whether it is finished.
func (bs *BroadcastService) ownGame(ctx context.Context, u *entity.User, gameUUID string) (*ipc.GameDocument, bool, error) {
	n, err := bs.queries.CountAnnotatedGamesOwned(ctx, models.CountAnnotatedGamesOwnedParams{
		GameUuids: []string{gameUUID}, CreatorUuid: u.UUID})
	if err != nil {
		return nil, false, apiserver.InternalErr(err)
	}
	if n != 1 {
		return nil, false, apiserver.PermissionDenied("you can only submit games you annotated")
	}
	doc, err := bs.gameStore.GetDocument(ctx, gameUUID)
	if err != nil {
		return nil, false, apiserver.InternalErr(err)
	}
	return doc, doc.PlayState == ipc.PlayState_GAME_OVER && bs.isAnnotatedGameDone(ctx, gameUUID), nil
}

// shownIn gives the broadcast game that shows an annotation, or nil.
func (bs *BroadcastService) shownIn(ctx context.Context, gameUUID string) (*models.GetBroadcastGameByUUIDRow, error) {
	row, err := bs.queries.GetBroadcastGameByUUID(ctx, gameUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	return &row, nil
}

func (bs *BroadcastService) SubmitGame(ctx context.Context, req *connect.Request[pb.SubmitGameRequest]) (
	*connect.Response[pb.SubmitGameResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, m.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	doc, finished, err := bs.ownGame(ctx, u, m.GameUuid)
	if err != nil {
		return nil, err
	}
	if !finished {
		return nil, apiserver.InvalidArg("finish annotating the game first")
	}
	if in, err := bs.shownIn(ctx, m.GameUuid); err != nil {
		return nil, err
	} else if in != nil {
		return nil, apiserver.InvalidArg("this game is already in " + in.BroadcastName)
	}

	feeds, err := bs.queries.ListBroadcastFeeds(ctx, broadcast.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	of, err := pickFeed(feeds, m.FeedId)
	if err != nil {
		return nil, err
	}
	feed := bs.feedAt(ctx, refOf(of))
	division := m.Division
	if division == "" && feed != nil {
		division = feed.firstDivision()
	}
	pairing, err := pairingAt(feed, division, m.Round, m.TableNumber)
	if err != nil {
		return nil, err
	}

	f := compareGame(doc, pairing)
	reason := f.reason
	if reason == "" && f.scoreDiff != "" && bs.tablesFitting(ctx, doc, feeds) > 1 {
		reason = f.scoreDiff + " These players had a similar result at another table."
	}
	if reason == "" {
		n, err := bs.queries.AcceptSubmittedGame(ctx, models.AcceptSubmittedGameParams{
			BroadcastID: broadcast.ID, FeedID: of.ID, GameUuid: m.GameUuid,
			Division: division, Round: m.Round, TableNumber: m.TableNumber,
			SubmittedBy: int32(u.ID), FeedPlayer1: f.player1, FeedPlayer2: f.player2,
		})
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		if n == 1 {
			bs.gameShown(ctx, broadcast.ID, m.GameUuid)
			return connect.NewResponse(&pb.SubmitGameResponse{Shown: true}), nil
		}
		reason = reasonTaken
	}

	n, err := bs.queries.SaveBroadcastSubmission(ctx, models.SaveBroadcastSubmissionParams{
		GameUuid: m.GameUuid, BroadcastID: broadcast.ID, FeedID: of.ID,
		Division: division, Round: m.Round, TableNumber: m.TableNumber,
		SubmittedBy: int32(u.ID), Reason: reason,
	})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if n == 0 {
		// Submitted twice at once, and the other was shown.
		return connect.NewResponse(&pb.SubmitGameResponse{Shown: true}), nil
	}
	return connect.NewResponse(&pb.SubmitGameResponse{Reason: reason}), nil
}

// gameShown does what follows from a broadcast showing a finished game that it
// didn't before: its event, its stats, and telling viewers.
func (bs *BroadcastService) gameShown(ctx context.Context, broadcastID int32, gameUUID string) {
	bs.addGamesToEvent(ctx, broadcastID, gameUUID)
	bs.HandleAnnotatedGameDone(ctx, gameUUID)
}

func (bs *BroadcastService) GetSubmissionOptions(ctx context.Context, req *connect.Request[pb.GetSubmissionOptionsRequest]) (
	*connect.Response[pb.GetSubmissionOptionsResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	gid := req.Msg.GameUuid
	doc, finished, err := bs.ownGame(ctx, u, gid)
	if err != nil {
		return nil, err
	}
	resp := &pb.GetSubmissionOptionsResponse{Finished: finished}

	in, err := bs.shownIn(ctx, gid)
	if err != nil {
		return nil, err
	}
	if in != nil {
		resp.ShownIn = &pb.GetBroadcastGameContextResponse{
			BroadcastSlug: in.BroadcastSlug, BroadcastName: in.BroadcastName,
			Division: in.Division, Round: in.Round, TableNumber: in.TableNumber,
			AnnotationDone: finished, FeedId: in.FeedID, FeedLabel: in.FeedLabel,
		}
		resp.ShownBySubmission = in.Origin == originSubmitted
		if feed := bs.feed(ctx, in.FeedID); feed != nil && resp.ShownBySubmission {
			if p, err := pairingAt(feed, in.Division, in.Round, in.TableNumber); err == nil {
				resp.ScoreDifference = compareGame(doc, p).scoreDiff
			}
		}
		return connect.NewResponse(resp), nil
	}

	s, err := bs.queries.GetBroadcastSubmission(ctx, gid)
	if err == nil {
		resp.Submission = &pb.BroadcastSubmission{
			GameUuid: gid, BroadcastSlug: s.BroadcastSlug, BroadcastName: s.BroadcastName,
			Reason: s.Reason, Declined: s.Declined, SubmitterUsername: u.Username,
			CreatedAt: timestamppb.New(s.CreatedAt.Time),
			Table:     &pb.BroadcastRoundGame{FeedId: s.FeedID, Division: s.Division, Round: s.Round, TableNumber: s.TableNumber},
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, apiserver.InternalErr(err)
	}

	broadcasts, err := bs.queries.GetBroadcastsForGame(ctx, gid)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	for _, b := range broadcasts {
		o := &pb.SubmissionBroadcast{Slug: b.Slug, Name: b.Name}
		feeds, err := bs.queries.ListBroadcastFeeds(ctx, b.ID)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		var found matches
		for _, f := range feeds {
			if stored := bs.feedAt(ctx, refOf(f)); stored != nil {
				o.Feeds = append(o.Feeds, feedToProto(f, stored))
				found.add(doc, f.ID, stored)
			}
		}
		if len(o.Feeds) > 0 {
			o.Divisions = o.Feeds[0].Divisions
		}
		o.Matches = slices.Concat(found.same, found.near, found.others)
		resp.Broadcasts = append(resp.Broadcasts, o)
	}
	return connect.NewResponse(resp), nil
}

// tablesFitting counts the tables an annotation could be of without a director
// having to look.
func (bs *BroadcastService) tablesFitting(ctx context.Context, doc *ipc.GameDocument, feeds []models.ListBroadcastFeedsRow) (n int) {
	for _, f := range feeds {
		stored := bs.feedAt(ctx, refOf(f))
		if stored == nil {
			continue
		}
		for _, fd := range stored.divisions {
			for round := 1; round <= fd.TotalRounds; round++ {
				for _, p := range GetRoundPairings(fd, round) {
					if compareGame(doc, p).reason == "" {
						n++
					}
				}
			}
		}
	}
	return n
}

// matches are the tables where the two players of an annotation met: those with
// its result, those with about its result, and the others.
type matches struct{ same, near, others []*pb.BroadcastRoundGame }

func (m *matches) add(doc *ipc.GameDocument, feedID int32, feed *parsedFeed) {
	for _, name := range feed.names {
		fd := feed.divisions[name]
		for round := 1; round <= fd.TotalRounds; round++ {
			for _, p := range GetRoundPairings(fd, round) {
				f := compareGame(doc, p)
				if !f.samePlayers {
					continue
				}
				switch t := feedTable(feedID, name, p); {
				case f.reason != "":
					m.others = append(m.others, t)
				case f.scoreDiff != "":
					m.near = append(m.near, t)
				default:
					m.same = append(m.same, t)
				}
			}
		}
	}
}

func feedTable(feedID int32, division string, p RoundPairing) *pb.BroadcastRoundGame {
	return &pb.BroadcastRoundGame{
		FeedId: feedID, Division: division, Round: int32(p.Round), TableNumber: int32(p.TableNumber),
		Player1Name: p.Player1Name, Player2Name: p.Player2Name,
		Player1Score: int32(p.Player1Score), Player2Score: int32(p.Player2Score),
		ScoresFinalized: p.Finalized,
	}
}

func (bs *BroadcastService) ListSubmissions(ctx context.Context, req *connect.Request[pb.ListSubmissionsRequest]) (
	*connect.Response[pb.ListSubmissionsResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}
	rows, err := bs.queries.ListBroadcastSubmissions(ctx, broadcast.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	stored := map[int32]*parsedFeed{}
	resp := &pb.ListSubmissionsResponse{}
	for _, s := range rows {
		feed, ok := stored[s.FeedID]
		if !ok {
			feed = bs.feed(ctx, s.FeedID)
			stored[s.FeedID] = feed
		}
		table := &pb.BroadcastRoundGame{FeedId: s.FeedID, Division: s.Division, Round: s.Round, TableNumber: s.TableNumber}
		if p, err := pairingAt(feed, s.Division, s.Round, s.TableNumber); err == nil {
			table = feedTable(s.FeedID, s.Division, p)
		}
		table.GameUuid, table.AnnotatorUsername = s.ShownGameUuid, s.ShownAnnotator
		resp.Submissions = append(resp.Submissions, &pb.BroadcastSubmission{
			GameUuid: s.GameUuid, BroadcastSlug: broadcast.Slug, BroadcastName: broadcast.Name,
			Reason: s.Reason, SubmitterUsername: s.Submitter, CreatedAt: timestamppb.New(s.CreatedAt.Time),
			Player1Name: s.Player1Name, Player2Name: s.Player2Name,
			Player1Score: s.Player1Score, Player2Score: s.Player2Score,
			Table: table,
		})
	}
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) ReviewSubmission(ctx context.Context, req *connect.Request[pb.ReviewSubmissionRequest]) (
	*connect.Response[pb.ReviewSubmissionResponse], error) {

	m := req.Msg
	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, m.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}
	gone := apiserver.InvalidArg("this submission or its table has changed, so look at it again")

	if !m.Approve {
		n, err := bs.queries.DeclineBroadcastSubmission(ctx, models.DeclineBroadcastSubmissionParams{
			GameUuid: m.GameUuid, BroadcastID: broadcast.ID})
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		if n == 0 {
			return nil, gone
		}
		return connect.NewResponse(&pb.ReviewSubmissionResponse{}), nil
	}

	s, err := bs.queries.GetBroadcastSubmission(ctx, m.GameUuid)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && s.BroadcastID != broadcast.ID) {
		return nil, gone
	}
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	doc, err := bs.gameStore.GetDocument(ctx, m.GameUuid)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	pairing, err := pairingAt(bs.feed(ctx, s.FeedID), s.Division, s.Round, s.TableNumber)
	if err != nil {
		return nil, err
	}
	f := compareGame(doc, pairing)
	n, err := bs.queries.ApproveBroadcastSubmission(ctx, models.ApproveBroadcastSubmissionParams{
		GameUuid: m.GameUuid, BroadcastID: broadcast.ID, FeedID: s.FeedID,
		Division: s.Division, Round: s.Round, TableNumber: s.TableNumber,
		FeedPlayer1: f.player1, FeedPlayer2: f.player2, Replaces: m.ReplacesGameUuid,
	})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if n == 0 {
		return nil, gone
	}
	bs.gameShown(ctx, broadcast.ID, m.GameUuid)
	return connect.NewResponse(&pb.ReviewSubmissionResponse{}), nil
}

func (bs *BroadcastService) WithdrawSubmission(ctx context.Context, req *connect.Request[pb.WithdrawSubmissionRequest]) (
	*connect.Response[pb.WithdrawSubmissionResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	n, err := bs.queries.WithdrawBroadcastSubmission(ctx, models.WithdrawBroadcastSubmissionParams{
		GameUuid: req.Msg.GameUuid, SubmittedBy: int32(u.ID)})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if n == 0 {
		return nil, apiserver.NotFound("this game isn't waiting for a director")
	}
	return connect.NewResponse(&pb.WithdrawSubmissionResponse{}), nil
}
