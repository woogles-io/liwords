package game

import (
	"context"
	"sync"
	"time"

	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// activeListTTL is how long the site-wide active games listing (the lobby) is
// served from memory. It is per server and may lag a little: a lobby view,
// not a position. A game that ends expires it (ExpireActiveList), so a
// finished game leaves the lobby at once.
const activeListTTL = 5 * time.Second

type activeList struct {
	sync.Mutex
	games   *pb.GameInfoResponses
	fetched time.Time
}

// ListActive lists the active games in a tournament, or site-wide with an
// empty tourneyID. The site-wide list is served from memory for a few
// seconds unless bust is set.
func (s *DBStore) ListActive(ctx context.Context, tourneyID string, bust bool) (*pb.GameInfoResponses, error) {
	if tourneyID != "" || bust {
		return s.listActive(ctx, tourneyID)
	}
	l := &s.activeList
	l.Lock()
	if l.games != nil && time.Since(l.fetched) < activeListTTL {
		games := l.games
		l.Unlock()
		return games, nil
	}
	l.Unlock()
	games, err := s.listActive(ctx, "")
	if err == nil {
		l.Lock()
		l.games, l.fetched = games, time.Now()
		l.Unlock()
	}
	return games, err
}

// ExpireActiveList makes the next site-wide listing read the database.
func (s *DBStore) ExpireActiveList() {
	s.activeList.Lock()
	s.activeList.fetched = time.Time{}
	s.activeList.Unlock()
}
