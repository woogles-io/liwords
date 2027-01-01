package irlevents

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/woogles-io/liwords/pkg/irlevents/sources"
	pb "github.com/woogles-io/liwords/rpc/api/proto/irl_event_service"
)

// boardwalk is a tournament on both sites, and others near it.
func boardwalk(e *testEnv, start, end string) {
	w := func(id, name, day, country string) sources.Listing {
		return sources.Listing{Source: sources.WESPA, ID: id, Name: name, Start: day, End: day, Lexicon: "CSW", Location: country, Country: country, Players: 5}
	}
	x := func(id, name string) sources.Listing {
		l := xt(id, name, start, "CSW")
		l.Players = 5
		return l
	}
	e.sites.finished = []sources.Listing{x("10", "Atlantic City, NJ (CSW)"), x("11", "Durham, NC (CSW)")}
	e.sites.wespa = []sources.Listing{w("20", "Boards on the Boardwalk", end, "USA"), w("21", "Lagos Open", end, "NGA")}
	e.sites.players = map[string][]string{
		"xt_tourney:10": {"Ann Ash", "Bo Birch", "Enoch Nwali", "Di Elm", "Cy Polak Oak"},
		"xt_tourney:11": {"Ann Ash", "Bo Birch", "Fi Fir", "Gus Gum", "Hal Hazel"},
		"wespa:20":      {"Di Elm", "Nwali, Enoch", "Bo Birch", "Ann Ash", "Cy Oak"},
		"wespa:21":      {"Di Elm", "Nwali, Enoch", "Bo Birch", "Ann Ash", "Cy Oak"},
	}
}

func TestOneEventForBothSites(t *testing.T) {
	for _, keys := range [][2]string{{"xt_tourney:10", "wespa:20"}, {"wespa:20", "xt_tourney:10"}} {
		t.Run(keys[0], func(t *testing.T) {
			e := setup(t)
			boardwalk(e, "2026-01-31", "2026-02-01")
			ev := e.pick("ann", keys[0])
			e.is.Equal(e.pick("bo", keys[1]).Uuid, ev.Uuid)
			got := e.get(ev.Slug)
			e.is.Equal(len(got.Sources), 2)
			e.is.Equal(got.Event.Lexicon, "CSW")
			e.is.Equal(got.Event.Name, ev.Name) // the first keeps its details
			// Those near it stay their own.
			e.is.True(e.pick("bo", "xt_tourney:11").Uuid != ev.Uuid)
			e.is.True(e.pick("bo", "wespa:21").Uuid != ev.Uuid)

			// It's offered once.
			f, err := e.svc.FindEvents(as("bo"), connect.NewRequest(&pb.FindEventsRequest{Date: "2026-01-31"}))
			e.is.NoErr(err)
			e.is.Equal(len(f.Msg.Candidates), 3)
		})
	}
}

func TestPickingBothTogetherMakesOneEvent(t *testing.T) {
	e := setup(t)
	boardwalk(e, "2026-01-31", "2026-02-01")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := []string{"xt_tourney:10", "wespa:20"}[i%2]
			if _, err := e.svc.PickEvent(as("ann"), connect.NewRequest(&pb.PickEventRequest{Key: key})); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	e.is.Equal(e.count(`SELECT COUNT(*) FROM irl_events WHERE merged_into IS NULL`), 1)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM irl_event_sources WHERE is_primary`), 1)
}

// One site can have the results days before the other.
func TestSyncMergesTwins(t *testing.T) {
	e := setup(t)
	today := time.Now().UTC().Format(sources.DateLayout)
	boardwalk(e, today, today)
	players := e.sites.players
	e.sites.players = nil
	x, w := e.pick("ann", "xt_tourney:10"), e.pick("bo", "wespa:20")
	e.is.True(x.Uuid != w.Uuid)
	e.game("g1", "bo")
	e.is.NoErr(e.attach("bo", w, "g1", 1))

	e.sites.players = players
	e.exec(`UPDATE irl_event_sources SET synced_at = NOW() - INTERVAL '2 days'`)
	e.is.NoErr(e.svc.SyncRecent(context.Background()))
	got := e.get(w.Slug) // leads to the older
	e.is.Equal(got.Event.Uuid, x.Uuid)
	e.is.Equal(len(got.Games), 1)
	e.is.Equal(len(got.Sources), 2)
}

func TestSeveralThatFitAreLeftAlone(t *testing.T) {
	e := setup(t)
	boardwalk(e, "2026-01-31", "2026-02-01")
	e.sites.players["xt_tourney:11"] = e.sites.players["xt_tourney:10"]
	e.is.Equal(len(e.get(e.pick("ann", "wespa:20").Slug).Sources), 1)
}

func TestFewPlayersMustMatchExactly(t *testing.T) {
	r := func(games int, players ...string) *sources.Results {
		return &sources.Results{Players: players, Games: games}
	}
	final := r(5, "Ann Ash", "Bo Birch")
	for _, c := range []struct {
		name string
		with *sources.Results
		want bool
	}{
		{"the same", r(5, "Birch, Bo", "Ann Ash"), true},
		{"another match of theirs", r(7, "Ann Ash", "Bo Birch"), false},
		{"another player", r(5, "Ann Ash", "Cy Oak"), false},
	} {
		if got := sameResults(final, c.with); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
	if sameResults(r(0, "Ann Ash", "Bo Birch"), r(0, "Ann Ash", "Bo Birch")) {
		t.Error("games aren't known")
	}
}

func TestMatchingLinksBothSites(t *testing.T) {
	e := setup(t)
	boardwalk(e, "2026-01-31", "2026-02-01")
	dismissed := []string{"xt_tourney:10", "xt_tourney:11", "wespa:20", "wespa:21"}
	first := e.handmade("ann", "Boardwalk Division 1", "2026-01-31", dismissed...)
	second := e.handmade("bo", "Boardwalk Division 2", "2026-01-31", append(dismissed, "event:"+first.Uuid)...)
	e.game("g1", "ann")
	e.game("g2", "bo")
	e.is.NoErr(e.attach("ann", first, "g1", 1))
	e.is.NoErr(e.attach("bo", second, "g2", 1))

	got, err := e.match("ann", first, "xt_tourney:10")
	e.is.NoErr(err)
	e.is.Equal(got.Uuid, first.Uuid)
	e.is.Equal(got.Name, "Atlantic City, NJ (CSW)")
	e.is.Equal(len(e.get(first.Slug).Sources), 2)

	// Another broadcast's event, matched to the other site's listing, joins it.
	got, err = e.match("bo", second, "wespa:20")
	e.is.NoErr(err)
	e.is.Equal(got.Uuid, first.Uuid)
	e.is.Equal(len(e.get(second.Slug).Games), 2)
}

func TestEventDays(t *testing.T) {
	l := func(source, start, end string) sources.Listing {
		return sources.Listing{Source: source, Start: start, End: end}
	}
	xt, wespa := l(sources.XTTourney, "2026-07-18", "2026-07-18"), l(sources.WESPA, "2026-07-22", "2026-07-22")
	for _, c := range []struct {
		name             string
		primary          sources.Listing
		others           []sources.Listing
		hadStart, hadEnd string
		start, end       string
	}{
		{"cross-tables, had days", xt, nil, "2026-07-17", "2026-07-22", "2026-07-18", "2026-07-22"},
		{"WESPA, had days", wespa, nil, "2026-07-18", "2026-07-23", "2026-07-18", "2026-07-22"},
		{"cross-tables with WESPA", xt, []sources.Listing{wespa}, "2026-07-10", "2026-07-24", "2026-07-18", "2026-07-22"},
		{"WESPA with cross-tables", wespa, []sources.Listing{xt}, "2026-07-10", "2026-07-24", "2026-07-18", "2026-07-22"},
		{"days that can't be right", wespa, nil, "2026-05-01", "2026-09-01", "2026-07-22", "2026-07-22"},
		{"both on one day", xt, []sources.Listing{l(sources.WESPA, "2026-07-18", "2026-07-18")}, "2026-07-18", "2026-07-20", "2026-07-18", "2026-07-18"},
		{"a source that gives both", l(sources.XTUpcoming, "2026-07-18", "2026-07-19"), nil, "2026-07-17", "2026-07-22", "2026-07-18", "2026-07-19"},
	} {
		if start, end := eventDays(c.primary, c.others, c.hadStart, c.hadEnd); start != c.start || end != c.end {
			t.Errorf("%s: got %s to %s", c.name, start, end)
		}
	}
}

func TestDaysOfBothSites(t *testing.T) {
	e := setup(t)
	boardwalk(e, "2026-01-31", "2026-02-01")
	for _, key := range []string{"xt_tourney:10", "wespa:20"} {
		got := e.get(e.pick("ann", key).Slug).Event
		e.is.Equal(got.StartDate, "2026-01-31")
		e.is.Equal(got.EndDate, "2026-02-01")
	}
}
