package analysis

import (
	"testing"

	"github.com/matryer/is"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	macondo "github.com/domino14/macondo/gen/api/proto/macondo"
)

// The sim's rollouts, time and endgame counts survive the result store's
// encoding (protojson, which keeps only fields the types know).
func TestStoredResultKeepsSimFields(t *testing.T) {
	is := is.New(t)
	in := &macondo.GameAnalysisResult{Turns: []*macondo.TurnAnalysis{{
		SimRollouts: 10944, SimMs: 8851, SimThreads: 16, SimEndgamePlies: 2,
		TopSimPlays: []*macondo.SimmedPlayInfo{{
			MoveDescription: "15H VERGE", Iterations: 1090,
			EndgameRollouts: 1012, EndgameWinProb: 0.259, RolloutMs: 812.5,
			PlyStats: []*macondo.PlyStats{{Ply: 1, Rollouts: 78}},
		}},
	}}}
	raw, err := protojson.Marshal(in)
	is.NoErr(err)
	out, err := unmarshalResult(raw)
	is.NoErr(err)
	is.True(proto.Equal(in, out))
}
