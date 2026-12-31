package broadcasts

// The feeds of a broadcast, and what games claimed from them start with.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/irlevents/sources"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/broadcast_service"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// maxFeeds bounds what one broadcast has us poll.
const maxFeeds = 10

var errNoFeed = apiserver.InvalidArg("this broadcast doesn't have that feed. Reload the page")

// pickFeed gives one of a broadcast's feeds by its ID, or the first for 0.
func pickFeed(feeds []models.ListBroadcastFeedsRow, id int32) (models.ListBroadcastFeedsRow, error) {
	for _, f := range feeds {
		if id == 0 || f.ID == id {
			return f, nil
		}
	}
	return models.ListBroadcastFeedsRow{}, errNoFeed
}

// pickRef is pickFeed for the stored copies.
func pickRef(refs []feedRef, id int32) (feedRef, error) {
	for _, r := range refs {
		if id == 0 || r.id == id {
			return r, nil
		}
	}
	return feedRef{}, errNoFeed
}

func refOf(f models.ListBroadcastFeedsRow) feedRef { return feedRef{id: f.ID, hash: f.ContentHash} }

// feedOf gives a feed of a broadcast by its ID, or the first for 0.
func (bs *BroadcastService) feedOf(ctx context.Context, broadcastID, id int32) (f models.ListBroadcastFeedsRow, err error) {
	feeds, err := bs.queries.ListBroadcastFeeds(ctx, broadcastID)
	if err != nil {
		return f, apiserver.InternalErr(err)
	}
	return pickFeed(feeds, id)
}

func feedToProto(f models.ListBroadcastFeedsRow, stored *parsedFeed) *pb.BroadcastFeed {
	r := &pb.BroadcastFeed{
		Id: f.ID,
		Settings: &pb.FeedSettings{
			Label: f.Label, Url: f.Url, UrlFormat: f.UrlFormat,
			PollIntervalSeconds: f.PollIntervalSeconds,
			PollStartTime:       protoTime(f.PollStartTime), PollEndTime: protoTime(f.PollEndTime),
			Lexicon: f.Lexicon, LetterDistribution: f.LetterDistribution, ChallengeRule: f.ChallengeRule,
		},
		CurrentRound: f.CurrentRound,
		FetchedAt:    protoTime(f.FetchedAt),
	}
	if stored != nil {
		r.Divisions = stored.names
	}
	// Only an error since the last successful fetch is news.
	if f.ConsecutiveFailures > 0 {
		r.Error, r.ErrorAt = f.LastError, protoTime(f.LastErrorAt)
	}
	return r
}

// checkFeed checks the settings of an outside feed, and fills in what they
// leave out.
func checkFeed(s *pb.FeedSettings) (*pb.FeedSettings, error) {
	if err := checkFeedURL(s.Url); err != nil {
		return nil, err
	}
	s.UrlFormat = cmp.Or(s.UrlFormat, "tsh_newt_json")
	if _, err := NewFeedParser(s.UrlFormat); err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return checkFeedSettings(s)
}

// checkFeedSettings checks what the settings of all feeds have.
func checkFeedSettings(s *pb.FeedSettings) (*pb.FeedSettings, error) {
	if err := checkChallengeRule(s.ChallengeRule); err != nil {
		return nil, err
	}
	s.Label = strings.TrimSpace(s.Label)
	if len(s.Label) > 100 {
		return nil, apiserver.InvalidArg("the feed's name is too long")
	}
	if s.PollIntervalSeconds <= 0 {
		s.PollIntervalSeconds = 300
	}
	s.Lexicon = cmp.Or(s.Lexicon, "CSW24")
	s.LetterDistribution = cmp.Or(s.LetterDistribution, "english")
	return s, nil
}

// checkLabel checks that a feed's label tells it from the others.
func checkLabel(label string, others []models.ListBroadcastFeedsRow) error {
	if label == "" && len(others) > 0 {
		return apiserver.InvalidArg("name each feed, to tell them apart")
	}
	for _, o := range others {
		if strings.EqualFold(o.Label, label) {
			return apiserver.InvalidArg("another feed of this broadcast has that name")
		}
	}
	return nil
}

func feedSaveErr(err error) error {
	pgErr := (*pgconn.PgError)(nil)
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return apiserver.InternalErr(err)
	}
	if pgErr.ConstraintName == "broadcast_feeds_tournament_key" {
		return connect.NewError(connect.CodeAlreadyExists, errors.New("that tournament already has a broadcast"))
	}
	return connect.NewError(connect.CodeAlreadyExists, errors.New("this broadcast already has a feed with that address"))
}

func (bs *BroadcastService) requireOutsideFeeds(ctx context.Context, u *entity.User) error {
	// Our server reads whatever address this is, so directing the broadcast
	// isn't enough.
	allowed, err := rbac.HasPermission(ctx, bs.queries, u.ID, rbac.CanCreateBroadcasts)
	if err != nil {
		return apiserver.InternalErr(err)
	}
	if !allowed {
		return apiserver.PermissionDenied("not permitted to set the address of a feed")
	}
	return nil
}

func (bs *BroadcastService) AddFeed(ctx context.Context, req *connect.Request[pb.AddFeedRequest]) (
	*connect.Response[pb.AddFeedResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	u, err := bs.requireDirector(ctx, broadcast.ID)
	if err != nil {
		return nil, err
	}
	s := req.Msg.Settings
	if s == nil {
		return nil, apiserver.InvalidArg("settings are required")
	}
	feeds, err := bs.queries.ListBroadcastFeeds(ctx, broadcast.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if len(feeds) >= maxFeeds {
		return nil, apiserver.InvalidArg("this broadcast has as many feeds as it can")
	}

	if slug := sources.WooglesSlug(s.Url); slug != "" {
		id, err := bs.queries.GetIRLTournamentUUIDBySlug(ctx, slug)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apiserver.InvalidArg("that isn't an in-person tournament on Woogles")
		}
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		if _, err := bs.tournamentToBroadcast(ctx, u, id.String); err != nil {
			return nil, err
		}
		s.Url, s.UrlFormat, s.PollIntervalSeconds = id.String, formatWooglesTournament, tournamentPollSeconds
		if s, err = checkFeedSettings(s); err != nil {
			return nil, err
		}
	} else {
		if err := bs.requireOutsideFeeds(ctx, u); err != nil {
			return nil, err
		}
		if s, err = checkFeed(s); err != nil {
			return nil, err
		}
	}

	nameFirst := len(feeds) == 1 && feeds[0].Label == ""
	if nameFirst {
		feeds[0].Label = strings.TrimSpace(req.Msg.FirstLabel)
		if feeds[0].Label == "" {
			return nil, apiserver.InvalidArg("name the feed there is now too, to tell them apart")
		}
	}
	if err := checkLabel(s.Label, feeds); err != nil {
		return nil, err
	}
	id, err := bs.queries.AddBroadcastFeed(ctx, models.AddBroadcastFeedParams{
		BroadcastID: broadcast.ID, Label: s.Label, Url: s.Url, UrlFormat: s.UrlFormat,
		PollIntervalSeconds: s.PollIntervalSeconds,
		PollStartTime:       pgTimestamptz(s.PollStartTime), PollEndTime: pgTimestamptz(s.PollEndTime),
		Lexicon: s.Lexicon, LetterDistribution: s.LetterDistribution, ChallengeRule: s.ChallengeRule,
	})
	if err != nil {
		return nil, feedSaveErr(err)
	}
	if nameFirst {
		if err := bs.queries.LabelBroadcastFeed(ctx, models.LabelBroadcastFeedParams{ID: feeds[0].ID, Label: feeds[0].Label}); err != nil {
			return nil, apiserver.InternalErr(err)
		}
	}
	log.Info().Str("slug", broadcast.Slug).Int32("feed", id).Str("by", u.Username).Str("url", s.Url).Msg("broadcast-feed-added")
	// So that its pairings are there at once. If this fails the panel says so, and
	// the poller tries again.
	if _, err := bs.pollFeed(ctx, feedToPoll{ID: id, Url: s.Url, UrlFormat: s.UrlFormat,
		BroadcastUuid: broadcast.Uuid, Slug: broadcast.Slug}); err != nil {
		log.Err(err).Str("slug", broadcast.Slug).Int32("feed", id).Msg("broadcast-poll-failed")
	}
	return connect.NewResponse(&pb.AddFeedResponse{FeedId: id}), nil
}

func (bs *BroadcastService) UpdateFeed(ctx context.Context, req *connect.Request[pb.UpdateFeedRequest]) (
	*connect.Response[pb.UpdateFeedResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	u, err := bs.requireDirector(ctx, broadcast.ID)
	if err != nil {
		return nil, err
	}
	if req.Msg.Settings == nil {
		return nil, apiserver.InvalidArg("settings are required")
	}
	feeds, err := bs.queries.ListBroadcastFeeds(ctx, broadcast.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	f, err := pickFeed(feeds, req.Msg.FeedId)
	if err != nil {
		return nil, err
	}
	if err := bs.updateFeed(ctx, u, feeds, f, req.Msg.Settings); err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.UpdateFeedResponse{}), nil
}

// updateFeed changes one of a broadcast's feeds, for one of its directors.
func (bs *BroadcastService) updateFeed(ctx context.Context, u *entity.User, feeds []models.ListBroadcastFeedsRow,
	f models.ListBroadcastFeedsRow, s *pb.FeedSettings) (err error) {

	if f.UrlFormat == formatWooglesTournament {
		s.Url, s.UrlFormat = f.Url, f.UrlFormat // it stays its tournament's
		s, err = checkFeedSettings(s)
	} else {
		if s.Url != f.Url || s.UrlFormat != f.UrlFormat {
			if err := bs.requireOutsideFeeds(ctx, u); err != nil {
				return err
			}
		}
		s, err = checkFeed(s)
	}
	if err != nil {
		return err
	}
	others := slices.DeleteFunc(slices.Clone(feeds), func(o models.ListBroadcastFeedsRow) bool { return o.ID == f.ID })
	if err := checkLabel(s.Label, others); err != nil {
		return err
	}
	if err := bs.queries.UpdateBroadcastFeed(ctx, models.UpdateBroadcastFeedParams{
		ID: f.ID, Label: s.Label, Url: s.Url, UrlFormat: s.UrlFormat,
		PollIntervalSeconds: s.PollIntervalSeconds,
		PollStartTime:       pgTimestamptz(s.PollStartTime), PollEndTime: pgTimestamptz(s.PollEndTime),
		Lexicon: s.Lexicon, LetterDistribution: s.LetterDistribution, ChallengeRule: s.ChallengeRule,
	}); err != nil {
		return feedSaveErr(err)
	}
	return nil
}

func (bs *BroadcastService) RemoveFeed(ctx context.Context, req *connect.Request[pb.RemoveFeedRequest]) (
	*connect.Response[pb.RemoveFeedResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	u, err := bs.requireDirector(ctx, broadcast.ID)
	if err != nil {
		return nil, err
	}
	if req.Msg.FeedId == 0 {
		return nil, errNoFeed
	}
	f, err := bs.feedOf(ctx, broadcast.ID, req.Msg.FeedId)
	if err != nil {
		return nil, err
	}
	n, err := bs.queries.RemoveBroadcastFeed(ctx, f.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if n == 0 {
		return nil, apiserver.InvalidArg("this feed has games, slots or submissions, or is the only one. Take those off it first")
	}
	log.Info().Str("slug", broadcast.Slug).Int32("feed", f.ID).Str("by", u.Username).Str("url", f.Url).Msg("broadcast-feed-removed")
	return connect.NewResponse(&pb.RemoveFeedResponse{}), nil
}

// requireAnnotator checks that a user can annotate a broadcast's games, which
// its annotators and directors can.
func (bs *BroadcastService) requireAnnotator(ctx context.Context, u *entity.User, broadcastID int32) error {
	ok, err := bs.queries.IsBroadcastAnnotator(ctx, models.IsBroadcastAnnotatorParams{BroadcastID: broadcastID, UserID: int32(u.ID)})
	if err == nil && !ok {
		ok, err = bs.canDirect(ctx, u, broadcastID)
	}
	if err != nil {
		return apiserver.InternalErr(err)
	}
	if !ok {
		return apiserver.PermissionDenied("not an annotator or director of this broadcast")
	}
	return nil
}

// feedTournament loads the tournament a feed is made from, or gives nil if it
// is an outside one.
func (bs *BroadcastService) feedTournament(ctx context.Context, f models.ListBroadcastFeedsRow) (*entity.Tournament, error) {
	if f.UrlFormat != formatWooglesTournament || bs.tournaments == nil {
		return nil, nil
	}
	t, err := bs.tournaments.Get(ctx, f.Url)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

// divisionSettings gives what games claimed in a division start with: what is
// set for it on the broadcast, or else in its tournament here, or else for the
// feed.
func divisionSettings(f models.ListBroadcastFeedsRow, division string,
	own []models.BroadcastDivisionSetting, t *entity.Tournament) *pb.DivisionSettings {

	r := &pb.DivisionSettings{FeedId: f.ID, Division: division,
		Lexicon: f.Lexicon, LetterDistribution: f.LetterDistribution, ChallengeRule: f.ChallengeRule}
	for _, o := range own {
		if o.FeedID == f.ID && o.Division == division {
			r.Lexicon, r.LetterDistribution, r.ChallengeRule = o.Lexicon, o.LetterDistribution, o.ChallengeRule
			r.Source = pb.DivisionSettings_DIVISION
			return r
		}
	}
	if g := tournamentGames(t, division); g.GetLexicon() != "" {
		r.Lexicon, r.Source = g.Lexicon, pb.DivisionSettings_TOURNAMENT
		r.LetterDistribution = cmp.Or(g.GetRules().GetLetterDistributionName(), f.LetterDistribution)
		// VOID is what it is when none was chosen.
		if rule := int32(g.ChallengeRule); checkChallengeRule(rule) == nil {
			r.ChallengeRule = rule
		}
	}
	return r
}

// tournamentGames gives the games a tournament's division plays, or nil.
func tournamentGames(t *entity.Tournament, division string) *ipc.GameRequest {
	if t == nil {
		return nil
	}
	d := t.Divisions[division]
	if d == nil || d.DivisionManager == nil {
		return nil
	}
	return d.DivisionManager.GetDivisionControls().GetGameRequest()
}

// settingsFor is divisionSettings for one division, or the feed's first one
// if it is empty.
func (bs *BroadcastService) settingsFor(ctx context.Context, f models.ListBroadcastFeedsRow, division string) (*pb.DivisionSettings, error) {
	if division == "" {
		division = bs.feedAt(ctx, refOf(f)).firstDivision()
	}
	own, err := bs.queries.ListDivisionSettings(ctx, f.BroadcastID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	t, err := bs.feedTournament(ctx, f)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	return divisionSettings(f, division, own, t), nil
}

func (bs *BroadcastService) GetDivisionSettings(ctx context.Context, req *connect.Request[pb.GetDivisionSettingsRequest]) (
	*connect.Response[pb.GetDivisionSettingsResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if err := bs.requireAnnotator(ctx, u, broadcast.ID); err != nil {
		return nil, err
	}
	feeds, err := bs.queries.ListBroadcastFeeds(ctx, broadcast.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	own, err := bs.queries.ListDivisionSettings(ctx, broadcast.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	resp := &pb.GetDivisionSettingsResponse{}
	for _, f := range feeds {
		t, err := bs.feedTournament(ctx, f)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		var names []string
		if stored := bs.feedAt(ctx, refOf(f)); stored != nil {
			names = stored.names
		}
		for _, name := range names {
			resp.Divisions = append(resp.Divisions, divisionSettings(f, name, own, t))
		}
		for _, o := range own {
			if o.FeedID == f.ID && !slices.Contains(names, o.Division) {
				d := divisionSettings(f, o.Division, own, t)
				d.Missing = true
				resp.Divisions = append(resp.Divisions, d)
			}
		}
	}
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) SetDivisionSettings(ctx context.Context, req *connect.Request[pb.SetDivisionSettingsRequest]) (
	*connect.Response[pb.SetDivisionSettingsResponse], error) {

	m := req.Msg
	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, m.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}
	f, err := bs.feedOf(ctx, broadcast.ID, m.FeedId)
	if err != nil {
		return nil, err
	}
	if m.Lexicon == "" {
		err = bs.queries.DeleteDivisionSettings(ctx, models.DeleteDivisionSettingsParams{FeedID: f.ID, Division: m.Division})
	} else {
		if err := checkChallengeRule(m.ChallengeRule); err != nil {
			return nil, err
		}
		if m.LetterDistribution == "" {
			return nil, apiserver.InvalidArg("letter_distribution is required")
		}
		division := strings.TrimSpace(m.Division)
		if division == "" || len(division) > 100 {
			return nil, apiserver.InvalidArg("which division?")
		}
		err = bs.queries.SaveDivisionSettings(ctx, models.SaveDivisionSettingsParams{FeedID: f.ID, Division: division,
			Lexicon: m.Lexicon, LetterDistribution: m.LetterDistribution, ChallengeRule: m.ChallengeRule})
	}
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	return connect.NewResponse(&pb.SetDivisionSettingsResponse{}), nil
}

func (bs *BroadcastService) GetTournamentGameSettings(ctx context.Context, req *connect.Request[pb.GetTournamentGameSettingsRequest]) (
	*connect.Response[pb.GetTournamentGameSettingsResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	t, err := bs.tournamentToBroadcast(ctx, u, req.Msg.TournamentId)
	if err != nil {
		return nil, err
	}
	resp := &pb.GetTournamentGameSettingsResponse{}
	first := true
	for name := range t.Divisions {
		g := tournamentGames(t, name)
		lexicon, rule := g.GetLexicon(), int32(g.GetChallengeRule())
		if first {
			resp.Lexicon, resp.ChallengeRule, first = lexicon, rule, false
			continue
		}
		if resp.Lexicon != lexicon {
			resp.Lexicon = ""
		}
		if resp.ChallengeRule != rule {
			resp.ChallengeRule = 0
		}
	}
	return connect.NewResponse(resp), nil
}
