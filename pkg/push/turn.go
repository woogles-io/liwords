package push

import (
	"encoding/json"
	"fmt"
	"net/url"
)

// turnMessage is what the service worker (liwords-ui/public/sw.js) shows.
// Deadline is the last moment (unix ms) the player can move; the service
// worker says it in the device's own time, so it never goes stale.
type turnMessage struct {
	GameID   string `json:"gameId"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Deadline int64  `json:"deadline"`
	// URL, when set, is what a click opens instead of the game. Service
	// workers from before it still open GameID.
	URL string `json:"url,omitempty"`
}

// TurnMessage is the push for a correspondence turn, worded as the
// notification an open game tab shows (showTurnNotification in
// liwords-ui/src/utils/notifications.ts).
func TurnMessage(gameID string, opponent string, deadline int64) []byte {
	if opponent == "" {
		opponent = "Opponent"
	}
	b, _ := json.Marshal(turnMessage{
		GameID:   gameID,
		Title:    "Your turn vs " + opponent,
		Body:     "It's your turn to play",
		Deadline: deadline,
	})
	return b
}

// SeasonStartedMessage is the one push a player gets when a league season
// starts, for all of its games: they start at once, and a push per game would
// be a burst the push service throttles. A click opens the league; gameID, a
// game waiting for the player's move, is for service workers that predate
// URL.
func SeasonStartedMessage(gameID, leagueSlug, leagueName string, season, games, yourMove int) []byte {
	body := fmt.Sprintf("You have %d games", games)
	if games == 1 {
		body = "You have 1 game"
	}
	if yourMove > 0 {
		body += fmt.Sprintf(", %d waiting for your move", yourMove)
	}
	b, _ := json.Marshal(turnMessage{
		GameID: gameID,
		Title:  fmt.Sprintf("%s season %d has started", leagueName, season),
		Body:   body,
		URL:    "/leagues/" + url.PathEscape(leagueSlug),
	})
	return b
}
