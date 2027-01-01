package stores

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
	"google.golang.org/protobuf/encoding/protojson"
)

type DBStore struct {
	dbPool  *pgxpool.Pool
	queries *models.Queries
}

type AnnotatedGame struct {
	GameUUID        string
	CreatorUUID     string
	CreatorUsername string
	Private         bool
	Finished        bool
	Players         []*ipc.PlayerInfo
	Lexicon         string
	Variant         string
	Created         time.Time
}

// annotatedGameVariant is the variant a game request stores. Annotated games
// made before the variant was stored have none: those on the 21x21 board are
// ZOMGWords, the rest classic.
func annotatedGameVariant(req *ipc.GameRequest) string {
	if req == nil || req.Rules == nil {
		return "classic"
	}
	if req.Rules.VariantName != "" {
		return req.Rules.VariantName
	}
	if req.Rules.BoardLayoutName == "SuperCrosswordGame" {
		return "classic_super"
	}
	return "classic"
}

func NewDBStore(p *pgxpool.Pool) (*DBStore, error) {
	return &DBStore{dbPool: p, queries: models.New(p)}, nil
}

func (s *DBStore) Disconnect() {
	s.dbPool.Close()
}

// CreateAnnotatedGame saves a new annotated game and its document. alongside,
// which may be nil, saves what has to be saved with it: if it fails, nothing is.
func (s *DBStore) CreateAnnotatedGame(ctx context.Context, creatorUUID string, gdoc *ipc.GameDocument,
	private bool, req *ipc.GameRequest, alongside func(q *models.Queries) error) error {
	gameUUID := gdoc.Uid
	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, `
	INSERT INTO annotated_game_metadata (game_uuid, creator_uuid, private_broadcast, done)
	VALUES ($1, $2, $3, $4)`, gameUUID, creatorUUID, private, false)

	if err != nil {
		return err
	}
	// Create a fake game request. XXX this is only to make it work with the rest
	// of the system. Otherwise, metadata API doesn't work. We will have to migrate
	// this.
	jsonReq, err := protojson.Marshal(req)
	if err != nil {
		return err
	}
	// Also insert it into the old games table. We will need to migrate this.
	_, err = tx.Exec(ctx, `
	INSERT INTO games (created_at, updated_at, uuid, type, game_request)
	VALUES (NOW(), NOW(), $1, $2, $3)
	`, gameUUID, ipc.GameType_ANNOTATED, jsonReq)
	if err != nil {
		return err
	}
	// All other fields are blank: the players are in the game's document.
	q := s.queries.WithTx(tx)
	if err := saveDocument(ctx, q, gdoc); err != nil {
		return err
	}
	if alongside != nil {
		if err := alongside(q); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	return nil
}

// TouchAnnotatedGame marks an annotated game as just changed (its games row's
// updated_at), as the editor's latest-game lookup orders by it.
func (s *DBStore) TouchAnnotatedGame(ctx context.Context, uuid string) error {
	_, err := s.dbPool.Exec(ctx, `
		UPDATE games SET updated_at = NOW()
		WHERE uuid = $1`, uuid)
	if err != nil {
		return err
	}
	return nil
}

func (s *DBStore) DeleteAnnotatedGame(ctx context.Context, uuid string) error {
	var gameID int
	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `SELECT id FROM games WHERE uuid = $1`, uuid).Scan(&gameID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE from game_comments WHERE game_id = $1`, gameID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE from annotated_game_metadata WHERE game_uuid = $1`, uuid)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM irl_event_games WHERE game_uuid = $1`, uuid)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM broadcast_submissions WHERE game_uuid = $1`, uuid)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM games WHERE uuid = $1`, uuid)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return nil
}

func (s *DBStore) MarkAnnotatedGameDone(ctx context.Context, uuid string) error {
	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `UPDATE annotated_game_metadata SET done = TRUE
					WHERE game_uuid = $1`, uuid)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE games SET updated_at = NOW() where uuid = $1`,
		uuid)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return nil
}

// OutstandingGames returns a list of game IDs for games that are not yet done being
// annotated. The system will only allow a certain number of games to remain
// undone for an annotator.
func (s *DBStore) OutstandingGames(ctx context.Context, creatorUUID string) ([]*AnnotatedGame, error) {
	rows, err := s.queries.OutstandingAnnotatedGames(ctx, creatorUUID)
	if err == pgx.ErrNoRows {
		log.Debug().Str("creatorUUID", creatorUUID).Msg("outstanding games - no rows match")
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	games := []*AnnotatedGame{}
	for _, row := range rows {
		games = append(games, &AnnotatedGame{
			GameUUID:    row.GameUuid,
			CreatorUUID: creatorUUID,
			Private:     row.PrivateBroadcast,
			Finished:    false,
		})
	}
	return games, nil
}

func (s *DBStore) GameOwnedBy(ctx context.Context, gid, uid string) (bool, error) {
	var ct int
	err := s.dbPool.QueryRow(ctx, `SELECT 1 FROM annotated_game_metadata
		WHERE creator_uuid = $1 AND game_uuid = $2 LIMIT 1`, uid, gid).Scan(&ct)
	if err != nil {
		return false, err
	}
	if ct == 1 {
		return true, nil
	}
	return false, nil
}

func (s *DBStore) GamesForEditor(ctx context.Context, editorID string, unfinished bool, limit, offset int) ([]*AnnotatedGame, error) {

	var rows pgx.Rows
	var err error
	var query string
	if editorID == "" {
		query = `
		WITH recent_meta AS MATERIALIZED (
			SELECT agm.game_uuid, agm.creator_uuid, agm.private_broadcast, agm.created_at
			FROM annotated_game_metadata agm
			WHERE agm.done = $1
			ORDER BY agm.created_at DESC
			LIMIT $2 OFFSET $3
		)
		SELECT rm.game_uuid, rm.creator_uuid, u.username,
			rm.private_broadcast, gd.document->'players', g.game_request, rm.created_at
		FROM recent_meta rm
		JOIN games g ON g.uuid = rm.game_uuid
		JOIN game_documents gd ON gd.game_id = rm.game_uuid
		JOIN users u ON u.uuid = rm.creator_uuid
		ORDER BY rm.created_at DESC
		`
		if rows, err = s.dbPool.Query(ctx, query, !unfinished, limit, offset); err != nil {
			if err == pgx.ErrNoRows {
				log.Debug().Msg("no games!")
				return nil, nil
			}
			return nil, err
		}
	} else {
		query = `
		WITH recent_meta AS MATERIALIZED (
			SELECT agm.game_uuid, agm.creator_uuid, agm.private_broadcast, agm.created_at
			FROM annotated_game_metadata agm
			WHERE agm.creator_uuid = $1 AND agm.done = $2
			ORDER BY agm.created_at DESC
			LIMIT $3 OFFSET $4
		)
		SELECT rm.game_uuid, rm.creator_uuid, 'dummyusername',
			rm.private_broadcast, gd.document->'players', g.game_request, rm.created_at
		FROM recent_meta rm
		JOIN games g ON g.uuid = rm.game_uuid
		JOIN game_documents gd ON gd.game_id = rm.game_uuid
		ORDER BY rm.created_at DESC
		`
		if rows, err = s.dbPool.Query(ctx, query, editorID, !unfinished, limit, offset); err != nil {
			if err == pgx.ErrNoRows {
				log.Debug().Str("creatorUUID", editorID).Msg("no games for this editor")
				return nil, nil
			}
			return nil, err
		}
	}

	defer rows.Close()

	games := []*AnnotatedGame{}
	for rows.Next() {
		var uuid string
		var creatorUUID string
		var creatorUsername string
		var private bool
		var docPlayers []documentPlayer
		var gameRequest entity.GameRequest
		var created time.Time

		if err := rows.Scan(&uuid, &creatorUUID, &creatorUsername, &private, &docPlayers, &gameRequest, &created); err != nil {
			return nil, err
		}
		players := make([]*ipc.PlayerInfo, len(docPlayers))
		for i, p := range docPlayers {
			players[i] = &ipc.PlayerInfo{UserId: p.UserID, Nickname: p.Nickname, FullName: p.RealName}
		}

		// Get lexicon from game request
		var lexicon string
		if gameRequest.GameRequest != nil {
			lexicon = gameRequest.GameRequest.Lexicon
		}

		games = append(games, &AnnotatedGame{
			GameUUID:        uuid,
			CreatorUUID:     creatorUUID,
			CreatorUsername: creatorUsername,
			Private:         private,
			Finished:        !unfinished,
			Players:         players,
			Lexicon:         lexicon,
			Variant:         annotatedGameVariant(gameRequest.GameRequest),
			Created:         created,
		})
	}
	return games, nil
}

func (s *DBStore) GameIsDone(ctx context.Context, gid string) (bool, error) {
	var done bool
	err := s.dbPool.QueryRow(ctx, `SELECT done FROM annotated_game_metadata
		WHERE game_uuid = $1`, gid).Scan(&done)
	if err != nil {
		return false, err
	}
	return done, nil
}

func (s *DBStore) RemoveGameFromAllCollections(ctx context.Context, gameID string) error {
	return s.queries.RemoveGameFromAllCollections(ctx, gameID)
}

func (s *DBStore) GetGameOwner(ctx context.Context, gameUUID string) (models.GetGameOwnerRow, error) {
	return s.queries.GetGameOwner(ctx, gameUUID)
}

// documentPlayer is a player as an annotated game's document (protojson)
// keeps it: the names its listings show.
type documentPlayer struct {
	Nickname string `json:"nickname"`
	RealName string `json:"realName"`
	UserID   string `json:"userId"`
}
