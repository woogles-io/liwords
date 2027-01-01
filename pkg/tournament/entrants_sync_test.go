package tournament_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/entrants"
	"github.com/woogles-io/liwords/pkg/tournament"
	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	pb "github.com/woogles-io/liwords/rpc/api/proto/tournament_service"
)

// fakeEntrants is another site, with the lists it has now.
type fakeEntrants struct {
	lists []entrants.List
	err   error
}

func (f *fakeEntrants) Fetch(_ context.Context, _ string, only []string) (*entrants.Event, error) {
	if f.err != nil {
		return nil, f.err
	}
	ev := &entrants.Event{Source: "nwl", Name: "Stamford, CT"}
	for _, l := range f.lists {
		if len(only) == 0 || slices.Contains(only, l.URL) {
			ev.Lists = append(ev.Lists, l)
		}
	}
	return ev, nil
}

func entrantsDiv(name string, players ...entrants.Player) entrants.Division {
	return entrants.Division{Name: name, Players: players}
}

func xtPlayer(name string, rating int) entrants.Player {
	return entrants.Player{Name: name, Rating: rating, Key: "xt:" + name}
}

func nwlList(divs ...entrants.Division) entrants.List {
	return entrants.List{URL: "nwl", Title: "Main Event", Lexicon: "NWL", Suggested: true, Divisions: divs}
}

func cswList(divs ...entrants.Division) entrants.List {
	return entrants.List{URL: "csw", Title: "Main Event", Lexicon: "CSW", Suggested: true, Divisions: divs}
}

func syncedNames(ps []*pb.SyncedPlayer) string {
	s := []string{}
	for _, p := range ps {
		s = append(s, p.Name+">"+p.Division)
	}
	return strings.Join(s, ",")
}

type syncTester struct {
	is     *is.I
	ctx    context.Context
	tstore tournament.TournamentStore
	id     string
	site   *fakeEntrants
}

func (s *syncTester) preview(req *pb.SyncEntrantsRequest) *pb.SyncEntrantsResponse {
	req.Id = s.id
	resp, err := tournament.SyncEntrants(s.ctx, s.tstore, s.site, req)
	s.is.NoErr(err)
	s.is.True(!resp.Applied)
	return resp
}

func (s *syncTester) apply(req *pb.SyncEntrantsRequest) *pb.SyncEntrantsResponse {
	req.Fingerprint = s.preview(req).Fingerprint
	resp, err := tournament.SyncEntrants(s.ctx, s.tstore, s.site, req)
	s.is.NoErr(err)
	s.is.True(resp.Applied)
	return resp
}

// roster is who is in each division, with their ratings.
func (s *syncTester) roster() map[string]map[string]int32 {
	t, err := s.tstore.Get(s.ctx, s.id)
	s.is.NoErr(err)
	r := map[string]map[string]int32{}
	for name, d := range t.Divisions {
		r[name] = map[string]int32{}
		for _, p := range d.DivisionManager.GetPlayers().GetPersons() {
			_, n, _ := strings.Cut(p.Id, ":")
			r[name][n] = p.Rating
		}
	}
	return r
}

func TestSyncEntrants(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	stores, _ := recreateDB()
	defer stores.Disconnect()
	tstore, us := stores.TournamentStore, stores.UserStore
	ty, err := tournament.NewTournament(ctx, tstore, tournamentName, "desc",
		makeTournamentPersons(map[string]int32{"Kieran:Kieran": 0}),
		entity.TypeStandard, "", "/tournament/sync", nil, nil, 0, true)
	is.NoErr(err)
	s := &syncTester{is, ctx, tstore, ty.UUID, &fakeEntrants{}}
	addByHand := func(division, name string, rating int32) {
		is.NoErr(tournament.AddPlayers(ctx, tstore, us, ty.UUID, division,
			&ipc.TournamentPersons{Persons: []*ipc.TournamentPerson{{Id: name, Rating: rating}}}))
	}

	// It isn't synced from anywhere yet.
	is.Equal(s.preview(&pb.SyncEntrantsRequest{}).Source, "")

	// The first sync. Ann is already here, added by hand.
	is.NoErr(tournament.AddDivision(ctx, tstore, ty.UUID, "Division 1"))
	is.NoErr(tournament.AddDivision(ctx, tstore, ty.UUID, "Spare"))
	addByHand("Division 1", "ann ash", 5)

	// A list with nobody on it yet deletes no divisions.
	s.site.lists = []entrants.List{nwlList()}
	is.Equal(len(s.preview(&pb.SyncEntrantsRequest{Source: "nwl"}).DivisionsDeleted), 0)

	early := entrants.List{URL: "early", Title: "Early Bird", Lexicon: "NWL", Divisions: []entrants.Division{entrantsDiv("1", xtPlayer("Zed", 1))}}
	s.site.lists = []entrants.List{
		nwlList(entrantsDiv("1", xtPlayer("Ann Ash", 2000), xtPlayer("Bo Day", 1900)), entrantsDiv("2", xtPlayer("Cy Ng", 1200), xtPlayer("Di Ox", 0))),
		cswList(entrantsDiv("1", xtPlayer("Ed Fu", 1500))), early}
	first := &pb.SyncEntrantsRequest{Source: "nwl"}
	resp := s.preview(first)
	is.Equal(s.roster(), map[string]map[string]int32{"Division 1": {"ann ash": 5}, "Spare": {}}) // nothing changed yet
	is.Equal(resp.DivisionsCreated, []string{"CSW", "NWL 1", "NWL 2"})
	is.Equal(syncedNames(resp.PlayersAdded), "Bo Day>NWL 1,Cy Ng>NWL 2,Di Ox>NWL 2,Ed Fu>CSW")
	is.Equal(syncedNames(resp.PlayersMoved), "ann ash>NWL 1")
	is.Equal([]bool{resp.Lists[0].Selected, resp.Lists[1].Selected, resp.Lists[2].Selected}, []bool{true, true, false})
	is.Equal(resp.DivisionsDeleted, []string{"Division 1", "Spare"}) // one is left empty, and one was
	is.Equal(len(resp.Notes), 0)
	s.apply(first)
	is.Equal(s.roster(), map[string]map[string]int32{
		"NWL 1": {"ann ash": 2000, "Bo Day": 1900}, "NWL 2": {"Cy Ng": 1200, "Di Ox": 0}, "CSW": {"Ed Fu": 1500}})

	// Syncing again changes nothing.
	resp = s.preview(&pb.SyncEntrantsRequest{})
	is.Equal(len(resp.PlayersAdded)+len(resp.PlayersMoved)+len(resp.PlayersRemoved)+len(resp.RatingsChanged)+
		len(resp.DivisionsCreated)+len(resp.DivisionsDeleted), 0)

	// The director renames a division and a player, rates an unrated one,
	// adds a walk-in and saves the settings. None of it is undone.
	is.NoErr(tournament.RenameDivision(ctx, tstore, ty.UUID, "NWL 2", "Beginners"))
	newName, rating := "Cyrus Ng", int32(700)
	is.NoErr(tournament.EditPlayer(ctx, tstore, us, ty.UUID, "Beginners", "Cy Ng", nil, &newName, nil))
	is.NoErr(tournament.EditPlayer(ctx, tstore, us, ty.UUID, "Beginners", "Di Ox", &rating, nil, nil))
	addByHand("NWL 1", "Walk In", 1000)
	is.NoErr(tournament.SetTournamentMetadata(ctx, tstore, &pb.TournamentMetadata{Id: ty.UUID, Name: "Renamed", Slug: "/tournament/sync", IrlMode: true}, false))
	resp = s.preview(&pb.SyncEntrantsRequest{})
	is.Equal(len(resp.PlayersAdded)+len(resp.PlayersMoved)+len(resp.PlayersRemoved)+len(resp.RatingsChanged)+
		len(resp.DivisionsCreated)+len(resp.DivisionsDeleted), 0)
	is.Equal(syncedNames(resp.PlayersKept), "Walk In>NWL 1")

	// There: Bo withdrew, Cy moved up, a third division opened, the CSW
	// one closed with Ed in NWL, and Ann's rating changed.
	s.site.lists = []entrants.List{
		nwlList(entrantsDiv("1", xtPlayer("Ann Ash", 2010), xtPlayer("Cy Ng", 1210)), entrantsDiv("2", xtPlayer("Di Ox", 0), xtPlayer("Ed Fu", 1500)),
			entrantsDiv("3", xtPlayer("Flo Gee", 300))),
		cswList(), early}
	resp = s.apply(&pb.SyncEntrantsRequest{})
	is.Equal(resp.DivisionsCreated, []string{"NWL 3"})
	is.Equal(resp.DivisionsDeleted, []string{"CSW"})
	is.Equal(syncedNames(resp.PlayersAdded), "Flo Gee>NWL 3")
	is.Equal(syncedNames(resp.PlayersMoved), "Cyrus Ng>NWL 1,Ed Fu>Beginners")
	is.Equal(syncedNames(resp.PlayersRemoved), "Bo Day>NWL 1")
	is.Equal(syncedNames(resp.RatingsChanged), "ann ash>NWL 1")
	want := map[string]map[string]int32{
		"NWL 1":     {"ann ash": 2010, "Cyrus Ng": 1210, "Walk In": 1000},
		"Beginners": {"Di Ox": 700, "Ed Fu": 1500}, "NWL 3": {"Flo Gee": 300}}
	is.Equal(s.roster(), want)

	// If the lists change between the preview and applying it, nothing is
	// done, and the answer is the new preview.
	s.site.lists[0].Divisions[2].Players = append(s.site.lists[0].Divisions[2].Players, xtPlayer("Gus Ho", 200))
	stale := s.preview(&pb.SyncEntrantsRequest{}).Fingerprint
	s.site.lists[0].Divisions[2].Players = append(s.site.lists[0].Divisions[2].Players, xtPlayer("Hal Io", 100))
	resp, err = tournament.SyncEntrants(ctx, tstore, s.site, &pb.SyncEntrantsRequest{Id: ty.UUID, Fingerprint: stale})
	is.NoErr(err)
	is.True(!resp.Applied && resp.Fingerprint != stale)
	is.Equal(syncedNames(resp.PlayersAdded), "Gus Ho>NWL 3,Hal Io>NWL 3")
	is.Equal(s.roster(), want)

	// A site that is down or has nothing removes nobody.
	s.site.err = errors.New("down")
	_, err = tournament.SyncEntrants(ctx, tstore, s.site, &pb.SyncEntrantsRequest{Id: ty.UUID})
	is.True(err != nil)
	s.site.err = nil
	s.site.lists = []entrants.List{nwlList(), cswList()}
	_, err = tournament.SyncEntrants(ctx, tstore, s.site, &pb.SyncEntrantsRequest{Id: ty.UUID})
	is.True(err != nil)
	is.Equal(s.roster(), want)
}

// A file is synced as a site's list is, but only when it is sent.
func TestSyncEntrantsCSV(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	stores, _ := recreateDB()
	defer stores.Disconnect()
	tstore, us := stores.TournamentStore, stores.UserStore
	ty, err := tournament.NewTournament(ctx, tstore, tournamentName, "desc",
		makeTournamentPersons(map[string]int32{"Kieran:Kieran": 0}),
		entity.TypeStandard, "", "/tournament/csv", nil, nil, 0, true)
	is.NoErr(err)
	is.NoErr(tournament.AddDivision(ctx, tstore, ty.UUID, "Open"))
	s := &syncTester{is, ctx, tstore, ty.UUID, &fakeEntrants{err: errors.New("no site is asked")}}

	// A division goes by its name in the file, or that of the one here that
	// differs only in capitals.
	resp := s.preview(&pb.SyncEntrantsRequest{Csv: "name,division\nAnn Ash,open\nBo Day,1\n"})
	is.Equal(syncedNames(resp.PlayersAdded), "Ann Ash>Open,Bo Day>1")
	is.Equal(resp.DivisionsCreated, []string{"1"})
	is.Equal(len(resp.DivisionsDeleted), 0)
	// Without divisions, there is no name to go by.
	resp = s.preview(&pb.SyncEntrantsRequest{Csv: "name\nAnn Ash\n"})
	is.Equal(syncedNames(resp.PlayersAdded), "Ann Ash>Division 1")

	s.apply(&pb.SyncEntrantsRequest{Csv: "name,rating,division\nAnn Ash,2000,1\nBo Day,,2\n",
		DivisionNames: map[string]string{"csv#2": "Beginners"}})
	is.Equal(s.roster(), map[string]map[string]int32{"1": {"Ann Ash": 2000}, "Beginners": {"Bo Day": 0}})
	is.NoErr(tournament.AddPlayers(ctx, tstore, us, ty.UUID, "1",
		&ipc.TournamentPersons{Persons: []*ipc.TournamentPerson{{Id: "Walk In", Rating: 1}}}))

	// It says when it was synced, and changes nothing.
	resp = s.preview(&pb.SyncEntrantsRequest{})
	is.Equal(resp.Source, entrants.CSVSource)
	is.True(resp.LastSynced != nil && resp.Fingerprint == "")

	// A newer file: Ann withdrew, Bo moved up and Cy entered. The division
	// keeps the name it was given.
	s.apply(&pb.SyncEntrantsRequest{Csv: "name,division\nBo Day,1\nCy Ng,2\n"})
	want := map[string]map[string]int32{"1": {"Walk In": 1, "Bo Day": 0}, "Beginners": {"Cy Ng": 0}}
	is.Equal(s.roster(), want)

	// The fingerprint is of what is in the file.
	stale := s.preview(&pb.SyncEntrantsRequest{Csv: "name\nDi Ox\n"}).Fingerprint
	resp, err = tournament.SyncEntrants(ctx, tstore, s.site, &pb.SyncEntrantsRequest{Id: ty.UUID, Csv: "name\nEd Fu\n", Fingerprint: stale})
	is.NoErr(err)
	is.True(!resp.Applied)
	_, err = tournament.SyncEntrants(ctx, tstore, s.site, &pb.SyncEntrantsRequest{Id: ty.UUID, Csv: "nonsense"})
	is.True(err != nil)
	is.Equal(s.roster(), want)
}

// Two people of one name can't both be in an IRL tournament, and someone in
// two lists goes in the first.
func TestSyncEntrantsSameNames(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	stores, _ := recreateDB()
	defer stores.Disconnect()
	ty, err := tournament.NewTournament(ctx, stores.TournamentStore, tournamentName, "desc",
		makeTournamentPersons(map[string]int32{"Kieran:Kieran": 0}),
		entity.TypeStandard, "", "/tournament/names", nil, nil, 0, true)
	is.NoErr(err)
	namesake := entrants.Player{Name: "Ann Ash", Rating: 900, Key: "xt:other"}
	s := &syncTester{is, ctx, stores.TournamentStore, ty.UUID, &fakeEntrants{lists: []entrants.List{
		nwlList(entrantsDiv("1", xtPlayer("Ann Ash", 2000), namesake), entrantsDiv("2", xtPlayer("Bo Day", 1000))),
		cswList(entrantsDiv("1", xtPlayer("Bo Day", 1100)))}}}
	resp := s.apply(&pb.SyncEntrantsRequest{Source: "nwl", DivisionNames: map[string]string{"nwl#1": "Open"}})
	is.Equal(len(resp.Notes), 2)
	is.Equal(s.roster(), map[string]map[string]int32{"Open": {"Ann Ash": 2000}, "NWL 2": {"Bo Day": 1000}, "CSW": {}})
	is.Equal(len(s.preview(&pb.SyncEntrantsRequest{}).PlayersAdded), 0)
}

// Only a tournament's director, and only of an IRL one, may sync it. No
// request here gets as far as asking a site.
func TestSyncEntrantsChecks(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	stores, cfg := recreateDB()
	defer stores.Disconnect()
	tstore, us := stores.TournamentStore, stores.UserStore
	svc := tournament.NewTournamentService(tstore, us, cfg, nil, stores.Queries)

	sync := func(username, slug string, irl bool) error {
		ty, err := tournament.NewTournament(ctx, tstore, tournamentName, "desc",
			makeTournamentPersons(map[string]int32{"Kieran:Kieran": 0}),
			entity.TypeStandard, "", slug, nil, nil, 0, irl)
		is.NoErr(err)
		uctx := apiserver.PlaceInContext(ctx, &entity.Session{Username: username, UserUUID: username})
		_, err = svc.SyncEntrants(uctx, connect.NewRequest(&pb.SyncEntrantsRequest{Id: ty.UUID, Source: "nonsense"}))
		return err
	}
	is.Equal(connect.CodeOf(sync("Josh", "/tournament/a", true)), connect.CodeUnauthenticated)
	is.True(strings.Contains(sync("Kieran", "/tournament/b", false).Error(), "IRL"))
	is.True(strings.Contains(sync("Kieran", "/tournament/c", true).Error(), entrants.ErrUnrecognized.Error()))
}
