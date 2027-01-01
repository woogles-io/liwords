package irlevents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/irlevents/sources"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/irl_event_service"
)

const (
	maxAttach   = 200
	maxListed   = 50
	maxDivision = 50
	maxRound    = 200
	maxTable    = 2000

	// An event added by hand has to say something of itself.
	minDescription = 20
	maxDescription = 2000
	// How many a user can add by hand in 7 days, unless they manage events.
	maxByHandPerWeek = 3
)

// Service is the IRLEventService.
type Service struct {
	userStore user.Store
	queries   *models.Queries
	db        *pgxpool.Pool
	sites     Sites
	now       func() time.Time
	syncPause time.Duration
}

func NewService(u user.Store, q *models.Queries, db *pgxpool.Pool, sites Sites) *Service {
	return &Service{userStore: u, queries: q, db: db, sites: sites, now: time.Now, syncPause: syncPause}
}

func (s *Service) log(ctx context.Context, err error, site string) {
	log.Ctx(ctx).Err(err).Str("site", site).Msg("irl-events-site-unavailable")
}

// logChange starts the log line of a change that a user made to an event.
func logChange(ctx context.Context, slug string, u *entity.User) *zerolog.Event {
	return log.Ctx(ctx).Info().Str("event", slug).Str("by", u.Username)
}

// connectErr gives an error the code its caller should see.
func connectErr(err error) error {
	var ce *connect.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ce):
		return err
	case errors.Is(err, errNoEvent), errors.Is(err, pgx.ErrNoRows):
		return apiserver.NotFound(errNoEvent.Error())
	case errors.Is(err, sources.ErrNotFound), errors.Is(err, errNotInPerson):
		return apiserver.NotFound(err.Error())
	case errors.Is(err, sources.ErrUnrecognized), errors.Is(err, errTwoBroadcasts):
		return apiserver.InvalidArg(err.Error())
	case errors.Is(err, errSynced):
		return apiserver.PermissionDenied(err.Error())
	}
	return apiserver.InternalErr(err)
}

// siteErr is connectErr for a call that read another site.
func siteErr(err error) error {
	if ce := connectErr(err); connect.CodeOf(ce) != connect.CodeInternal {
		return ce
	}
	return connect.NewError(connect.CodeUnavailable, errors.New("could not read that tournament from its site. Try again later"))
}

func (s *Service) canManage(ctx context.Context, u *entity.User) (bool, error) {
	return rbac.HasPermission(ctx, s.queries, u.ID, rbac.CanManageEvents)
}

// mayChange tells if a user can edit a handmade event's details or match it
// to a source: whoever made it, and moderators.
func (s *Service) mayChange(ctx context.Context, u *entity.User, e models.IrlEvent) (bool, error) {
	if e.AddedBy.Valid && e.AddedBy.Int64 == int64(u.ID) {
		return true, nil
	}
	return s.canManage(ctx, u)
}

// byHandLeft is how many more events a user can add by hand now, or nil if
// there is no limit for them.
func (s *Service) byHandLeft(ctx context.Context, u *entity.User) (*int32, error) {
	if ok, err := s.canManage(ctx, u); err != nil || ok {
		return nil, err
	}
	n, err := s.queries.CountRecentHandmadeIRLEvents(ctx, models.CountRecentHandmadeIRLEventsParams{
		AddedBy: int64(u.ID), Since: pgtype.Timestamptz{Time: s.now().AddDate(0, 0, -7), Valid: true}})
	left := int32(max(maxByHandPerWeek-n, 0))
	return &left, err
}

func parseEventUUID(id string) (uuid.UUID, error) {
	u, err := uuid.Parse(id)
	if err != nil {
		return u, apiserver.InvalidArg("invalid event")
	}
	return u, nil
}

func parseDay(d string) (time.Time, error) {
	t, err := time.Parse(sources.DateLayout, d)
	if err != nil || t.Year() < 1930 || t.Year() > 2200 {
		return t, apiserver.InvalidArg("give the date as YYYY-MM-DD")
	}
	return t, nil
}

func (s *Service) eventProto(ctx context.Context, e models.IrlEvent) (*pb.IRLEvent, error) {
	p, err := primarySource(ctx, s.queries, e.ID)
	if err != nil {
		return nil, err
	}
	out := &pb.IRLEvent{Uuid: e.Uuid.String(), Slug: e.Slug, Name: e.Name, Kind: e.Kind,
		StartDate: dateStr(e.StartDate), EndDate: dateStr(e.EndDate), Location: e.Location, Lexicon: e.Lexicon,
		Description: e.Description}
	if p != nil {
		out.PrimarySource = p.Source
	} else if e.AddedBy.Valid {
		if out.CreatorUsername, err = s.queries.GetUsernameByID(ctx, int32(e.AddedBy.Int64)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) eventProtoByID(ctx context.Context, id int64) (*pb.IRLEvent, error) {
	e, err := s.queries.GetIRLEvent(ctx, id)
	if err != nil {
		return nil, connectErr(err)
	}
	out, err := s.eventProto(ctx, e)
	return out, connectErr(err)
}

func (c candidate) proto() *pb.Candidate {
	return &pb.Candidate{Key: c.key, Source: c.Source, Name: c.Name, StartDate: c.Start, EndDate: c.End,
		Location: c.Location, Lexicon: c.Lexicon, NumPlayers: int32(c.Players), NumDivisions: int32(c.Divisions),
		Url: c.URL, EventSlug: c.eventSlug}
}

func (s *Service) FindEvents(ctx context.Context, req *connect.Request[pb.FindEventsRequest]) (*connect.Response[pb.FindEventsResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	d, err := parseDay(req.Msg.Date)
	if err != nil {
		return nil, err
	}
	found, unavailable, err := s.find(ctx, d, d)
	if err != nil {
		return nil, connectErr(err)
	}
	// The nearest to the date first, and those here before other sites'.
	away := func(c candidate) time.Duration {
		if c.Start <= req.Msg.Date && c.End >= req.Msg.Date {
			return 0
		}
		return min(pgDate(c.Start).Time.Sub(d).Abs(), pgDate(c.End).Time.Sub(d).Abs())
	}
	slices.SortStableFunc(found, func(a, b candidate) int { return cmp.Compare(away(a), away(b)) })
	resp := &pb.FindEventsResponse{Unavailable: unavailable}
	if resp.ByHandLeft, err = s.byHandLeft(ctx, u); err != nil {
		return nil, connectErr(err)
	}
	words := strings.Fields(normalName(req.Msg.Name))
	for _, c := range found {
		name := normalName(c.Name)
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(name, w) }) {
			resp.Candidates = append(resp.Candidates, c.proto())
		}
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) FindEventByLink(ctx context.Context, req *connect.Request[pb.FindEventByLinkRequest]) (*connect.Response[pb.FindEventByLinkResponse], error) {
	if _, err := apiserver.AuthUser(ctx, s.userStore); err != nil {
		return nil, err
	}
	c, err := s.byLink(ctx, req.Msg.Link)
	if err != nil {
		return nil, siteErr(err)
	}
	return connect.NewResponse(&pb.FindEventByLinkResponse{Candidate: c.proto()}), nil
}

func (s *Service) PickEvent(ctx context.Context, req *connect.Request[pb.PickEventRequest]) (*connect.Response[pb.PickEventResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	id, err := s.pick(ctx, req.Msg.Key, u.ID)
	if err != nil {
		return nil, siteErr(err)
	}
	e, err := s.eventProtoByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.PickEventResponse{Event: e}), nil
}

// EventOfTournament is the event of an in-person tournament here, made now if
// it has none.
func (s *Service) EventOfTournament(ctx context.Context, tournamentID string, by uint) (uuid.UUID, error) {
	id, err := s.pick(ctx, sources.WooglesTournament+":"+tournamentID, by)
	if err != nil {
		return uuid.UUID{}, err
	}
	e, err := s.queries.GetIRLEvent(ctx, id)
	return e.Uuid, err
}

// details are what a user types of a handmade event.
type details struct {
	name, kind, location, lexicon, description string
	start, end                                 time.Time
}

func checkDetails(name, kind, start, end, location, lexicon, description string) (d details, err error) {
	clean := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	d = details{name: clean(name), kind: kind, location: clean(location), lexicon: strings.TrimSpace(lexicon),
		description: strings.TrimSpace(description)}
	if d.name == "" || utf8.RuneCountInString(d.name) > maxNameLen || utf8.RuneCountInString(d.location) > maxNameLen || len(d.lexicon) > 20 {
		return d, apiserver.InvalidArg("the event needs a name, and its name and location can't be too long")
	}
	if d.location == "" {
		return d, apiserver.InvalidArg("say where the event was")
	}
	if n := utf8.RuneCountInString(d.description); n < minDescription || n > maxDescription {
		return d, apiserver.InvalidArg(fmt.Sprintf("describe the event, in %d to %d characters", minDescription, maxDescription))
	}
	if !slices.Contains([]string{kindTournament, "club", "casual"}, kind) {
		return d, apiserver.InvalidArg("an event is a tournament, club or casual")
	}
	if d.start, err = parseDay(start); err != nil {
		return d, err
	}
	if end == "" {
		end = start
	}
	if d.end, err = parseDay(end); err != nil {
		return d, err
	}
	if d.end.Before(d.start) || d.end.After(d.start.AddDate(0, 0, maxEventDays)) {
		return d, apiserver.InvalidArg("the event's last day must be on or after its first, and within a year or so")
	}
	return d, nil
}

// CreateEvent makes an event by hand, once the user has said that it is none
// of those found.
func (s *Service) CreateEvent(ctx context.Context, req *connect.Request[pb.CreateEventRequest]) (*connect.Response[pb.CreateEventResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	d, err := checkDetails(m.Name, m.Kind, m.StartDate, m.EndDate, m.Location, m.Lexicon, m.Description)
	if err != nil {
		return nil, err
	}
	if left, err := s.byHandLeft(ctx, u); err != nil {
		return nil, connectErr(err)
	} else if left != nil && *left == 0 {
		return nil, connect.NewError(connect.CodeResourceExhausted,
			fmt.Errorf("you can add %d events by hand in a week. Contact us if you need more", maxByHandPerWeek))
	}
	// A site that can't be read doesn't stop anyone: the event can be matched
	// to it later.
	found, _, err := s.find(ctx, d.start, d.end)
	if err != nil {
		return nil, connectErr(err)
	}
	start, end := d.start.Format(sources.DateLayout), d.end.Format(sources.DateLayout)
	resp := &pb.CreateEventResponse{}
	for _, c := range found {
		if c.eventSlug != "" && normalName(c.Name) == normalName(d.name) && c.Start <= end && c.End >= start {
			return nil, connect.NewError(connect.CodeAlreadyExists,
				fmt.Errorf("%s (%s) is already here. Pick it from the list", c.Name, c.Start))
		}
		if !slices.Contains(m.DismissedKeys, c.key) {
			resp.Undismissed = append(resp.Undismissed, c.proto())
		}
	}
	if len(resp.Undismissed) > 0 {
		return connect.NewResponse(resp), nil
	}
	row, err := insertEvent(ctx, s.queries, models.InsertIRLEventParams{Slug: slugFor(d.name, start), Name: d.name,
		Kind: d.kind, StartDate: pgDate(start), EndDate: pgDate(end), Location: d.location, Lexicon: d.lexicon,
		Description: d.description, AddedBy: int8(u.ID)})
	if err != nil {
		return nil, connectErr(err)
	}
	logChange(ctx, row.Slug, u).Str("source", "").Msg("irl-event-created")
	if resp.Event, err = s.eventProtoByID(ctx, row.ID); err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) UpdateEvent(ctx context.Context, req *connect.Request[pb.UpdateEventRequest]) (*connect.Response[pb.UpdateEventResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	eu, err := parseEventUUID(m.EventUuid)
	if err != nil {
		return nil, err
	}
	d, err := checkDetails(m.Name, m.Kind, m.StartDate, m.EndDate, m.Location, m.Lexicon, m.Description)
	if err != nil {
		return nil, err
	}
	var id int64
	var slug string
	err = s.inTx(ctx, func(q *models.Queries) error {
		e, err := q.LockIRLEventByUUID(ctx, eu)
		if err != nil {
			return err
		}
		id = e.ID
		if p, err := primarySource(ctx, q, e.ID); err != nil {
			return err
		} else if p != nil {
			return errSynced
		}
		if ok, err := s.mayChange(ctx, u, e); err != nil {
			return err
		} else if !ok {
			return apiserver.PermissionDenied("only whoever made this event can edit it")
		}
		slug = e.Slug
		if err := q.SetIRLEventDescription(ctx, models.SetIRLEventDescriptionParams{ID: e.ID, Description: d.description}); err != nil {
			return err
		}
		return q.SetIRLEventDetails(ctx, models.SetIRLEventDetailsParams{ID: e.ID, Name: d.name, Kind: d.kind,
			StartDate: pgtype.Date{Time: d.start, Valid: true}, EndDate: pgtype.Date{Time: d.end, Valid: true},
			Location: d.location, Lexicon: d.lexicon})
	})
	if err != nil {
		return nil, connectErr(err)
	}
	logChange(ctx, slug, u).Msg("irl-event-edited")
	e, err := s.eventProtoByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.UpdateEventResponse{Event: e}), nil
}

// DeleteEvent deletes a handmade event that nothing is in.
func (s *Service) DeleteEvent(ctx context.Context, req *connect.Request[pb.DeleteEventRequest]) (*connect.Response[pb.DeleteEventResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	eu, err := parseEventUUID(req.Msg.EventUuid)
	if err != nil {
		return nil, err
	}
	var slug string
	err = s.inTx(ctx, func(q *models.Queries) error {
		// Locked, so nothing can be put in it meanwhile.
		e, err := q.LockIRLEventByUUID(ctx, eu)
		if err != nil {
			return err
		}
		slug = e.Slug
		if ok, err := s.mayChange(ctx, u, e); err != nil {
			return err
		} else if !ok {
			return apiserver.PermissionDenied("only whoever made this event can delete it")
		}
		n, err := q.DeleteEmptyIRLEvent(ctx, e.ID)
		if err == nil && n == 0 {
			return apiserver.InvalidArg("only an event added by hand, with no games, broadcasts or collections, can be deleted")
		}
		return err
	})
	if err != nil {
		return nil, connectErr(err)
	}
	logChange(ctx, slug, u).Msg("irl-event-deleted")
	return connect.NewResponse(&pb.DeleteEventResponse{}), nil
}

func (s *Service) ListEvents(ctx context.Context, req *connect.Request[pb.ListEventsRequest]) (*connect.Response[pb.ListEventsResponse], error) {
	lim := req.Msg.Limit
	if lim <= 0 || lim > maxListed {
		lim = maxListed
	}
	p := models.ListIRLEventsParams{Words: strings.Fields(strings.ToLower(req.Msg.Name)), Lim: lim, Off: max(req.Msg.Offset, 0)}
	for _, d := range []struct {
		given string
		to    *pgtype.Date
	}{{req.Msg.FromDate, &p.FromDate}, {req.Msg.UntilDate, &p.UntilDate}} {
		if d.given == "" {
			continue
		}
		t, err := parseDay(d.given)
		if err != nil {
			return nil, err
		}
		*d.to = pgtype.Date{Time: t, Valid: true}
	}
	rows, err := s.queries.ListIRLEvents(ctx, p)
	if err != nil {
		return nil, connectErr(err)
	}
	resp := &pb.ListEventsResponse{}
	for _, e := range rows {
		resp.Events = append(resp.Events, &pb.IRLEvent{Uuid: e.Uuid.String(), Slug: e.Slug, Name: e.Name, Kind: e.Kind,
			StartDate: dateStr(e.StartDate), EndDate: dateStr(e.EndDate), Location: e.Location, Lexicon: e.Lexicon,
			GameCount: e.GameCount, PrimarySource: e.Source})
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) GetEvent(ctx context.Context, req *connect.Request[pb.GetEventRequest]) (*connect.Response[pb.GetEventResponse], error) {
	e, err := s.queries.GetIRLEventBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, connectErr(err)
	}
	resp := &pb.GetEventResponse{}
	if resp.Event, err = s.eventProto(ctx, e); err != nil {
		return nil, connectErr(err)
	}
	srcs, err := s.queries.GetIRLEventSources(ctx, e.ID)
	if err != nil {
		return nil, connectErr(err)
	}
	for _, src := range srcs {
		resp.Sources = append(resp.Sources, &pb.EventSource{Source: src.Source, Url: src.Url, Primary: src.IsPrimary})
		if src.Source == sources.WooglesTournament && resp.TournamentId == "" {
			resp.TournamentId = src.ExternalID
		}
	}
	games, err := s.queries.GetIRLEventGames(ctx, e.ID)
	if err != nil {
		return nil, connectErr(err)
	}
	resp.Event.GameCount = int32(len(games))
	for _, g := range games {
		resp.Games = append(resp.Games, &pb.EventGame{GameUuid: g.GameUuid, Division: g.Division,
			Round: g.Round.Int32, TableNumber: g.TableNumber.Int32,
			Player1Name: g.Player1Name, Player2Name: g.Player2Name, Player1Score: g.Player1Score, Player2Score: g.Player2Score,
			Done: g.Done, AnnotatorUuid: g.AnnotatorUuid, AnnotatorUsername: g.AnnotatorUsername,
			InBroadcast: g.InBroadcast, Lexicon: g.Lexicon})
	}
	bs, err := s.queries.GetIRLEventBroadcasts(ctx, e.ID)
	if err != nil {
		return nil, connectErr(err)
	}
	for _, b := range bs {
		resp.Broadcasts = append(resp.Broadcasts, &pb.EventBroadcast{Slug: b.Slug, Name: b.Name, Active: b.Active})
	}
	cs, err := s.queries.GetIRLEventCollections(ctx, e.ID)
	if err != nil {
		return nil, connectErr(err)
	}
	for _, c := range cs {
		resp.Collections = append(resp.Collections, &pb.EventCollection{Uuid: c.Uuid.String(), Title: c.Title, CreatorUsername: c.CreatorUsername})
	}
	// Anyone can look; what they can change is for those signed in.
	if u, err := apiserver.AuthUser(ctx, s.userStore); err == nil {
		if resp.CanMerge, err = s.canManage(ctx, u); err != nil {
			return nil, connectErr(err)
		}
		handmade := resp.Event.PrimarySource == ""
		mine := e.AddedBy.Valid && e.AddedBy.Int64 == int64(u.ID)
		resp.CanEdit = handmade && (mine || resp.CanMerge)
		resp.CanMatch = resp.CanEdit || resp.CanMerge
		if len(resp.Broadcasts) == 0 {
			if resp.CanBroadcast, err = s.canBroadcast(ctx, u, resp.TournamentId); err != nil {
				return nil, connectErr(err)
			}
		}
		// Private collections aren't listed, so deleting can still be refused.
		resp.CanDelete = resp.CanEdit && len(resp.Games)+len(resp.Broadcasts)+len(resp.Collections) == 0
	}
	return connect.NewResponse(resp), nil
}

// canBroadcast tells if a user can add the broadcast of an event: of its
// tournament here, or if it has none, of an outside feed.
func (s *Service) canBroadcast(ctx context.Context, u *entity.User, tournamentID string) (bool, error) {
	if tournamentID == "" {
		return rbac.HasPermission(ctx, s.queries, u.ID, rbac.CanCreateBroadcasts)
	}
	role, err := s.queries.GetTournamentDirectorByUUID(ctx, models.GetTournamentDirectorByUUIDParams{
		Uuid: pgtype.Text{String: tournamentID, Valid: true}, UserID: int32(u.ID)})
	if err == nil && role == models.TournamentDirectorRoleDirector {
		return true, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	return rbac.HasPermission(ctx, s.queries, u.ID, rbac.CanManageTournaments)
}

func (s *Service) AttachGames(ctx context.Context, req *connect.Request[pb.AttachGamesRequest]) (*connect.Response[pb.AttachGamesResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	eu, err := parseEventUUID(req.Msg.EventUuid)
	if err != nil {
		return nil, err
	}
	if n := len(req.Msg.Games); n == 0 || n > maxAttach {
		return nil, apiserver.InvalidArg(fmt.Sprintf("give 1 to %d games", maxAttach))
	}
	ids := []string{}
	for _, g := range req.Msg.Games {
		if slices.Contains(ids, g.GameUuid) {
			return nil, apiserver.InvalidArg("a game is given twice")
		}
		if utf8.RuneCountInString(g.Division) > maxDivision || g.Round < 0 || g.Round > maxRound || g.TableNumber < 0 || g.TableNumber > maxTable {
			return nil, apiserver.InvalidArg("invalid division, round or table")
		}
		ids = append(ids, g.GameUuid)
	}
	err = s.inTx(ctx, func(q *models.Queries) error {
		e, err := q.LockIRLEventByUUID(ctx, eu)
		if err != nil {
			return err
		}
		owned, err := q.CountAnnotatedGamesOwned(ctx, models.CountAnnotatedGamesOwnedParams{GameUuids: ids, CreatorUuid: u.UUID})
		if err != nil {
			return err
		}
		if owned != int64(len(ids)) {
			return apiserver.PermissionDenied("you can only add games you annotated")
		}
		elsewhere, err := q.CountGamesInOtherEventsBroadcasts(ctx, models.CountGamesInOtherEventsBroadcastsParams{GameUuids: ids, EventID: e.ID})
		if err != nil {
			return err
		}
		if elsewhere > 0 {
			return apiserver.InvalidArg("a game shown in a broadcast stays in that broadcast's event")
		}
		for _, g := range req.Msg.Games {
			// The broadcast says where its games were played.
			if in, err := q.IsGameInEventBroadcast(ctx, g.GameUuid); err != nil {
				return err
			} else if in {
				continue
			}
			if err := q.PutIRLEventGame(ctx, models.PutIRLEventGameParams{GameUuid: g.GameUuid, EventID: e.ID,
				Division:    strings.TrimSpace(g.Division),
				Round:       pgtype.Int4{Int32: g.Round, Valid: g.Round > 0},
				TableNumber: pgtype.Int4{Int32: g.TableNumber, Valid: g.TableNumber > 0},
				AddedBy:     int8(u.ID)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, connectErr(err)
	}
	return connect.NewResponse(&pb.AttachGamesResponse{}), nil
}

func (s *Service) DetachGame(ctx context.Context, req *connect.Request[pb.DetachGameRequest]) (*connect.Response[pb.DetachGameResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	gid := req.Msg.GameUuid
	err = s.inTx(ctx, func(q *models.Queries) error {
		of, err := q.GetIRLEventOfGame(ctx, gid)
		if err != nil {
			return err
		}
		e, err := q.LockIRLEventByUUID(ctx, of.Uuid)
		if err != nil {
			return err
		}
		owned, err := q.CountAnnotatedGamesOwned(ctx, models.CountAnnotatedGamesOwnedParams{GameUuids: []string{gid}, CreatorUuid: u.UUID})
		if err != nil {
			return err
		}
		if owned == 0 {
			p, err := primarySource(ctx, q, e.ID)
			if err != nil {
				return err
			}
			ok := false
			if p == nil {
				ok, err = s.mayChange(ctx, u, e)
			} else {
				ok, err = s.canManage(ctx, u)
			}
			if err != nil {
				return err
			}
			if !ok {
				return apiserver.PermissionDenied("only its annotator can take this game out of the event")
			}
		}
		if in, err := q.IsGameInEventBroadcast(ctx, gid); err != nil {
			return err
		} else if in {
			return apiserver.InvalidArg("a game shown in a broadcast stays in that broadcast's event")
		}
		return q.RemoveIRLEventGame(ctx, gid)
	})
	if err != nil {
		return nil, connectErr(err)
	}
	return connect.NewResponse(&pb.DetachGameResponse{}), nil
}

func (s *Service) GetEventOf(ctx context.Context, req *connect.Request[pb.GetEventOfRequest]) (*connect.Response[pb.GetEventOfResponse], error) {
	resp := &pb.GetEventOfResponse{}
	var err error
	switch m := req.Msg; {
	case m.GameUuid != "":
		var r models.GetIRLEventOfGameRow
		if r, err = s.queries.GetIRLEventOfGame(ctx, m.GameUuid); err == nil {
			resp = &pb.GetEventOfResponse{EventUuid: r.Uuid.String(), Slug: r.Slug, Name: r.Name,
				Division: r.Division, Round: r.Round.Int32, TableNumber: r.TableNumber.Int32}
		}
	case m.CollectionUuid != "":
		cu, perr := uuid.Parse(m.CollectionUuid)
		if perr != nil {
			return nil, apiserver.InvalidArg("invalid collection")
		}
		var r models.GetIRLEventOfCollectionRow
		if r, err = s.queries.GetIRLEventOfCollection(ctx, cu); err == nil {
			resp = &pb.GetEventOfResponse{EventUuid: r.Uuid.String(), Slug: r.Slug, Name: r.Name}
		}
	case m.BroadcastSlug != "":
		var r models.GetIRLEventOfBroadcastRow
		if r, err = s.queries.GetIRLEventOfBroadcast(ctx, m.BroadcastSlug); err == nil {
			resp = &pb.GetEventOfResponse{EventUuid: r.Uuid.String(), Slug: r.Slug, Name: r.Name}
		}
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, connectErr(err)
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) GetOwnCollectionGames(ctx context.Context, req *connect.Request[pb.GetOwnCollectionGamesRequest]) (*connect.Response[pb.GetOwnCollectionGamesResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	cu, err := uuid.Parse(req.Msg.CollectionUuid)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid collection")
	}
	rows, err := s.queries.GetOwnCollectionGames(ctx, models.GetOwnCollectionGamesParams{CreatorUuid: u.UUID, CollectionUuid: cu})
	if err != nil {
		return nil, connectErr(err)
	}
	resp := &pb.GetOwnCollectionGamesResponse{}
	for _, g := range rows {
		resp.Games = append(resp.Games, &pb.OwnCollectionGame{GameUuid: g.GameID, ChapterNumber: g.ChapterNumber,
			ChapterTitle: g.ChapterTitle, Player1Name: g.Player1Name, Player2Name: g.Player2Name,
			EventUuid: g.EventUuid, EventName: g.EventName, Division: g.Division, Round: g.Round, InBroadcast: g.InBroadcast})
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) LinkCollection(ctx context.Context, req *connect.Request[pb.LinkCollectionRequest]) (*connect.Response[pb.LinkCollectionResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	cu, err := uuid.Parse(req.Msg.CollectionUuid)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid collection")
	}
	err = s.inTx(ctx, func(q *models.Queries) error {
		p := models.SetCollectionEventParams{Uuid: cu, CreatorID: int32(u.ID)}
		if req.Msg.EventUuid != "" {
			eu, err := parseEventUUID(req.Msg.EventUuid)
			if err != nil {
				return err
			}
			e, err := q.LockIRLEventByUUID(ctx, eu)
			if err != nil {
				return err
			}
			p.EventID = eventID(e.ID)
		}
		n, err := q.SetCollectionEvent(ctx, p)
		if err == nil && n == 0 {
			return apiserver.PermissionDenied("you don't own this collection")
		}
		return err
	})
	if err != nil {
		return nil, connectErr(err)
	}
	return connect.NewResponse(&pb.LinkCollectionResponse{}), nil
}

func (s *Service) LinkBroadcast(ctx context.Context, req *connect.Request[pb.LinkBroadcastRequest]) (*connect.Response[pb.LinkBroadcastResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	eu, err := parseEventUUID(req.Msg.EventUuid)
	if err != nil {
		return nil, err
	}
	b, err := s.queries.GetBroadcastBySlug(ctx, req.Msg.BroadcastSlug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	ok, err := s.queries.IsBroadcastDirector(ctx, models.IsBroadcastDirectorParams{BroadcastID: b.ID, UserID: int32(u.ID)})
	if err == nil && !ok {
		ok, err = rbac.HasPermission(ctx, s.queries, u.ID, rbac.CanManageBroadcasts)
	}
	if err != nil {
		return nil, connectErr(err)
	}
	if !ok {
		return nil, apiserver.PermissionDenied("not a director of this broadcast")
	}
	err = s.inTx(ctx, func(q *models.Queries) error {
		e, err := q.LockIRLEventByUUID(ctx, eu)
		if err != nil {
			return err
		}
		if others, err := q.CountOtherBroadcastsOfEvent(ctx, models.CountOtherBroadcastsOfEventParams{EventID: e.ID, BroadcastID: b.ID}); err != nil {
			return err
		} else if others > 0 {
			return connect.NewError(connect.CodeAlreadyExists, errors.New("that event already has a broadcast"))
		}
		if err := q.SetBroadcastEvent(ctx, models.SetBroadcastEventParams{ID: b.ID, EventID: e.ID}); err != nil {
			return err
		}
		return q.AddBroadcastGamesToEvent(ctx, b.ID)
	})
	if err != nil {
		return nil, connectErr(err)
	}
	return connect.NewResponse(&pb.LinkBroadcastResponse{}), nil
}

func (s *Service) MatchEvent(ctx context.Context, req *connect.Request[pb.MatchEventRequest]) (*connect.Response[pb.MatchEventResponse], error) {
	u, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}
	eu, err := parseEventUUID(req.Msg.EventUuid)
	if err != nil {
		return nil, err
	}
	// Read the other site before locking anything: it can be slow.
	var l *sources.Listing
	var into int64
	if strings.HasPrefix(req.Msg.Key, eventKey) {
		into, err = s.pick(ctx, req.Msg.Key, u.ID)
	} else {
		source, id, _ := strings.Cut(req.Msg.Key, ":")
		l, err = s.fetch(ctx, source, id)
	}
	if err != nil {
		return nil, siteErr(err)
	}
	var result int64
	err = s.inTx(ctx, func(q *models.Queries) error {
		e, err := q.LockIRLEventByUUID(ctx, eu)
		if err != nil {
			return err
		}
		result = e.ID
		p, err := primarySource(ctx, q, e.ID)
		if err != nil {
			return err
		}
		manage, err := s.canManage(ctx, u)
		if err != nil {
			return err
		}
		mine := p == nil && e.AddedBy.Valid && e.AddedBy.Int64 == int64(u.ID)
		if !manage && !mine {
			return apiserver.PermissionDenied("only whoever made this event, or a moderator, can match it")
		}
		if l != nil {
			if into, err = addSource(ctx, q, e.ID, *l); err != nil || into == 0 {
				return err
			}
		}
		// It has an event already. Whoever made this one can fold it into a
		// synced event, but not into somebody else's handmade one.
		if !manage {
			if other, err := primarySource(ctx, q, into); err != nil {
				return err
			} else if other == nil {
				return apiserver.PermissionDenied("only a moderator can merge two handmade events")
			}
		}
		result = into
		return merge(ctx, q, e.ID, into)
	})
	if err != nil {
		return nil, connectErr(err)
	}
	if l != nil { // the daily sync looks for the twins of recent events only
		result = s.pickedTwin(ctx, result, *l)
	}
	e, err := s.eventProtoByID(ctx, result)
	if err != nil {
		return nil, err
	}
	logChange(ctx, e.Slug, u).Str("from", eu.String()).Str("to", req.Msg.Key).Msg("irl-event-matched")
	return connect.NewResponse(&pb.MatchEventResponse{Event: e}), nil
}

func (s *Service) MergeEvents(ctx context.Context, req *connect.Request[pb.MergeEventsRequest]) (*connect.Response[pb.MergeEventsResponse], error) {
	u, err := apiserver.AuthenticateWithPermission(ctx, s.userStore, s.queries, rbac.CanManageEvents)
	if err != nil {
		return nil, err
	}
	from, err := s.pick(ctx, eventKey+req.Msg.FromUuid, u.ID)
	if err != nil {
		return nil, connectErr(err)
	}
	into, err := s.pick(ctx, eventKey+req.Msg.IntoUuid, u.ID)
	if err != nil {
		return nil, connectErr(err)
	}
	if from == into {
		return nil, apiserver.InvalidArg("those are the same event")
	}
	if err := s.inTx(ctx, func(q *models.Queries) error { return merge(ctx, q, from, into) }); err != nil {
		return nil, connectErr(err)
	}
	e, err := s.eventProtoByID(ctx, into)
	if err != nil {
		return nil, err
	}
	logChange(ctx, e.Slug, u).Str("from", req.Msg.FromUuid).Msg("irl-event-merged")
	return connect.NewResponse(&pb.MergeEventsResponse{Event: e}), nil
}
