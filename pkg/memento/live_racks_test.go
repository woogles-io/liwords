package memento

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"
)

// A live game's image shows no rack, now or at any earlier move: anyone can
// load it. A finished game's is drawn as it is.
func TestLiveGameImageHasNoRacks(t *testing.T) {
	is := is.New(t)
	raw, err := os.ReadFile("./testdata/gh1.json")
	is.NoErr(err)
	finished := &macondopb.GameHistory{}
	is.NoErr(json.Unmarshal(raw, finished))
	is.True(finished.LastKnownRacks[0] != "" || finished.LastKnownRacks[1] != "")

	is.Equal(imageHistory(finished), finished)

	live := &macondopb.GameHistory{}
	is.NoErr(json.Unmarshal(raw, live))
	live.PlayState = macondopb.PlayState_PLAYING
	drawn := imageHistory(live)
	is.Equal(drawn.LastKnownRacks, []string{"", ""})
	for _, e := range drawn.Events {
		is.Equal(e.Rack, "")
		is.Equal(e.Exchanged, "")
	}
	is.True(live.Events[0].Rack != "") // the caller's history is left alone

	// And it still draws, at the latest position and an earlier one, as the
	// default image (the one that draws live games; -v2 refuses them).
	for _, n := range []int{len(live.Events) + 1, 3} {
		_, err := RenderImage(context.Background(), drawn,
			WhichFile{FileType: "png", HasNextEventNum: true, NextEventNum: n})
		is.NoErr(err)
	}
}
