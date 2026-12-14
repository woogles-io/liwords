package xwordbridge

// Games as liwords keeps them: dealing a new one, and playing a move into one.

import (
	macondoconfig "github.com/domino14/macondo/config"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

const (
	// gameHistoryVersion and gameHistoryDescription are what macondo wrote
	// into the header of every game history it created. They are kept as they
	// were: stored games, S3 archives and GCG exports carry them.
	gameHistoryVersion     = 2
	gameHistoryDescription = "Created with Macondo"
)

// DealGame starts a game for req: an empty board, a full bag, seven tiles
// dealt to each player, and the history's header. The caller gives it its ID
// and ID authority.
func DealGame(cfg *macondoconfig.Config, req *pb.GameRequest, players []*macondopb.PlayerInfo) (
	*macondopb.GameHistory, *entity.Referee, error) {

	rules, err := RulesForLive(cfg, RulesSpec{
		Lexicon:            req.Lexicon,
		BoardLayout:        req.Rules.BoardLayoutName,
		LetterDistribution: req.Rules.LetterDistributionName,
		Variant:            req.Rules.VariantName,
		ChallengeRule:      req.ChallengeRule,
	})
	if err != nil {
		return nil, nil, err
	}
	st, err := xwordgame.NewState(rules.Layout.Dim())
	if err != nil {
		return nil, nil, err
	}
	if err := st.FillBag(rules.LetterDistribution); err != nil {
		return nil, nil, err
	}
	alph := rules.LetterDistribution.TileMapping()
	racks := make([]string, xwordgame.MaxPlayers)
	for p := range racks {
		if _, err := st.DrawToFull(xwordgame.DefaultRand, p); err != nil {
			return nil, nil, err
		}
		racks[p] = tilemapping.MachineWord(st.Rack(p)).UserVisible(alph)
	}

	hplayers := make([]*macondopb.PlayerInfo, len(players))
	for i, p := range players {
		hplayers[i] = &macondopb.PlayerInfo{Nickname: p.Nickname, RealName: p.RealName, UserId: p.UserId}
	}
	hist := &macondopb.GameHistory{
		Players:            hplayers,
		Description:        gameHistoryDescription,
		Events:             []*macondopb.GameEvent{},
		LastKnownRacks:     racks,
		Version:            gameHistoryVersion,
		Lexicon:            req.Lexicon,
		Variant:            req.Rules.VariantName,
		LetterDistribution: req.Rules.LetterDistributionName,
		BoardLayout:        req.Rules.BoardLayoutName,
		ChallengeRule:      req.ChallengeRule,
		PlayState:          macondopb.PlayState_PLAYING,
	}
	return hist, &entity.Referee{State: st, Rules: rules}, nil
}

// Commit writes a move xwordgame decided into g: its events and the history
// fields they change, and the position after it.
func Commit(g *entity.Game, s *xwordgame.State, em *Emitted) {
	hist := g.History()
	hist.Events = append(hist.Events, em.Events...)
	if p := em.LastKnownRackPlayer; p >= 0 && p < len(hist.LastKnownRacks) {
		hist.LastKnownRacks[p] = em.LastKnownRack
	}
	hist.PlayState = em.PlayState
	if em.FinalScores != nil {
		hist.FinalScores = em.FinalScores
		hist.Winner = em.Winner
	}
	g.Referee.State = s
}

// Play decides a tile placement, pass or exchange for the player on turn in
// g and commits it, with millisRemaining on the mover's clock. It is a move
// without what liwords does around one (the clock, messages, turn rows), for
// setting up a position.
func Play(g *entity.Game, m *xwordgame.Move, millisRemaining int32) error {
	ref := g.Referee
	before := ref.State
	s := before.Clone()
	res, err := s.ApplyMove(ref.Rules, nil, m)
	if err != nil {
		return err
	}
	em, err := MoveEvents(before, s, m, res, ref.Rules.LetterDistribution.TileMapping(), millisRemaining)
	if err != nil {
		return err
	}
	Commit(g, s, em)
	return nil
}

// PlayWord plays tiles, as a client would send them ("8D", "QI", with "." for
// a tile played through), for the player on turn in g. See Play.
func PlayWord(g *entity.Game, coords, tiles string) error {
	ref := g.Referee
	m, err := MoveFromClient(ref.State, &pb.ClientGameplayEvent{
		Type: pb.ClientGameplayEvent_TILE_PLACEMENT, PositionCoords: coords, Tiles: tiles,
	}, ref.Rules.LetterDistribution.TileMapping())
	if err != nil {
		return err
	}
	return Play(g, m, 0)
}

// SetRacks gives the players exactly these racks, in the letters players see,
// the bag taking back what they held; the history's last known racks follow.
// For setting up a position.
func SetRacks(g *entity.Game, racks ...string) error {
	ref := g.Referee
	alph := ref.Rules.LetterDistribution.TileMapping()
	st := ref.State.Clone()
	for p := range racks {
		if err := st.AssignRack(p, nil); err != nil {
			return err
		}
	}
	for p, r := range racks {
		tiles, err := tilemapping.ToMachineLetters(r, alph)
		if err != nil {
			return err
		}
		if err := st.AssignRack(p, tiles); err != nil {
			return err
		}
	}
	ref.State = st
	for p := range racks {
		g.History().LastKnownRacks[p] = tilemapping.MachineWord(st.Rack(p)).UserVisible(alph)
	}
	return nil
}

// SetChallengeRule changes the game's challenge rule, in its history and in
// the rules it is played by. The request keeps the rule it asked for. For
// setting up a position.
func SetChallengeRule(g *entity.Game, rule macondopb.ChallengeRule) error {
	cr, err := ChallengeRuleFromMacondo(rule)
	if err != nil {
		return err
	}
	rules := *g.Referee.Rules
	rules.ChallengeRule = cr
	g.Referee.Rules = &rules
	g.History().ChallengeRule = rule
	return nil
}
