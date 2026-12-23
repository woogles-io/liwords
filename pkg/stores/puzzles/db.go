package puzzles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lithammer/shortuuid/v4"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	commontest "github.com/woogles-io/liwords/pkg/common"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
	"github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
)

type DBStore struct {
	dbPool  *pgxpool.Pool
	queries *models.Queries
	// histories reads archived games' histories (S3); nil without S3.
	histories HistoryFetcher
}

// HistoryFetcher reads an archived game's history (*game.HistoryArchiver).
type HistoryFetcher interface {
	Fetch(ctx context.Context, s3Key string) (*macondopb.GameHistory, error)
}

// SetHistoryFetcher has puzzles read their games' histories from S3, where
// every finished game is archived, rather than games.history.
func (s *DBStore) SetHistoryFetcher(f HistoryFetcher) {
	s.histories = f
}

// gameSource is where a puzzle's game's history is: its S3 key, or, for a
// game with none, its bytea -- only a game made for puzzles (CreateRaw), which
// isn't archived. The history is fetched before GetPuzzle's transaction, so
// no connection is held during an S3 download, and a failed fetch records no
// attempt.
type gameSource struct {
	gameID int
	key    pgtype.Text
	bytea  []byte
}

// readGameSource is a puzzle's game's source; found is false for no such
// puzzle.
func (s *DBStore) readGameSource(ctx context.Context, puzzleUUID string) (src gameSource, found bool, err error) {
	err = s.dbPool.QueryRow(ctx, `SELECT g.id, g.history_s3_key,
		CASE WHEN g.history_s3_key IS NULL OR g.history_s3_key IN ('', '0') THEN g.history END
		FROM puzzles p JOIN games g ON g.id = p.game_id WHERE p.uuid = $1`, puzzleUUID).
		Scan(&src.gameID, &src.key, &src.bytea)
	if errors.Is(err, pgx.ErrNoRows) {
		return src, false, nil
	}
	return src, err == nil, err
}

// gameHistory is the history of a puzzle's game: from S3 when it is archived
// there, else (a game made for puzzles) from its bytea.
func (s *DBStore) gameHistory(ctx context.Context, src gameSource) (*macondopb.GameHistory, error) {
	key, gameID := src.key.String, src.gameID
	if src.key.Valid && key != "" && key != "0" {
		if s.histories == nil {
			return nil, fmt.Errorf("game %d is archived, and there is no S3 to read it from", gameID)
		}
		hist, err := s.histories.Fetch(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("game %d: reading its archive %s: %w", gameID, key, err)
		}
		return hist, nil
	}
	if len(src.bytea) == 0 {
		return nil, fmt.Errorf("game %d: not archived, and no history", gameID)
	}
	hist := &macondopb.GameHistory{}
	if err := proto.Unmarshal(src.bytea, hist); err != nil {
		return nil, err
	}
	return hist, nil
}

// gameRequest is a puzzle's game's request and UUID.
func gameRequest(ctx context.Context, tx pgx.Tx, gameID int) (*ipc.GameRequest, string, error) {
	var uuid string
	var reqBytes []byte
	err := tx.QueryRow(ctx, `SELECT uuid, game_request FROM games WHERE id = $1`, gameID).Scan(&uuid, &reqBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("no rows for games table: %d", gameID)
	}
	if err != nil {
		return nil, "", err
	}
	gr := &ipc.GameRequest{}
	if err := protojson.Unmarshal(reqBytes, gr); err != nil {
		return nil, "", err
	}
	return gr, uuid, nil
}

type answer struct {
	EventType   int32
	Row         int32
	Column      int32
	Direction   int32
	Position    string
	PlayedTiles string
	Exchanged   string
	Score       int32
	IsBingo     bool
}

var UnseenCondition = ""
var UnratedCondition = " AND (correct IS NOT NULL OR attempts != 0)"
var UnansweredCondition = " AND (correct IS NOT NULL)"

func NewDBStore(p *pgxpool.Pool) (*DBStore, error) {
	queries := models.New(p)
	return &DBStore{dbPool: p, queries: queries}, nil
}

func (s *DBStore) Disconnect() {
	s.dbPool.Close()
}

func (s *DBStore) CreateGenerationLog(ctx context.Context, req *puzzle_service.PuzzleGenerationJobRequest) (int, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return -1, err
	}

	id, err := s.queries.CreatePuzzleGenerationLog(ctx, data)
	if err != nil {
		return -1, err
	}

	return int(id), nil
}

func (s *DBStore) UpdateGenerationLogStatus(ctx context.Context, id int, fulfilled bool, procErr error) error {
	errorStatus := pgtype.Text{}
	if procErr != nil {
		errorStatus.Valid = true
		errorStatus.String = procErr.Error()
	}
	rowsAffected, err := s.queries.UpdateGenerationLogStatus(ctx, models.UpdateGenerationLogStatusParams{
		ErrorStatus: errorStatus,
		Fulfilled:   pgtype.Bool{Bool: fulfilled, Valid: true},
		ID:          int64(id),
	})
	if err != nil {
		return err
	}
	if rowsAffected != 1 {
		return fmt.Errorf("no rows affecting when updating log %d", id)
	}

	return nil
}

func (s *DBStore) GetJobLogs(ctx context.Context, limit, offset int) ([]*puzzle_service.PuzzleJobLog, error) {
	var createdAt pgtype.Timestamptz
	var completedAt pgtype.Timestamptz
	rows, err := s.dbPool.Query(ctx,
		`SELECT id, request, fulfilled, error_status, created_at, completed_at
	 FROM puzzle_generation_logs
	 ORDER by created_at DESC
	 LIMIT $1
	 OFFSET $2
	 `, limit, offset)

	jobLogs := []*puzzle_service.PuzzleJobLog{}
	for rows.Next() {
		jobLog := puzzle_service.PuzzleJobLog{}
		fulfilled := &pgtype.Bool{}
		errorStatus := &pgtype.Text{}

		err = rows.Scan(&jobLog.Id, &jobLog.Request, fulfilled, errorStatus, &createdAt, &completedAt)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if fulfilled.Valid {
			jobLog.Fulfilled = fulfilled.Bool
		} else {
			jobLog.Fulfilled = false
		}
		if errorStatus.Valid {
			jobLog.ErrorStatus = errorStatus.String
		} else {
			jobLog.ErrorStatus = ""
		}
		if createdAt.Valid {
			jobLog.CreatedAt = timestamppb.New(createdAt.Time)
		}
		if completedAt.Valid {
			jobLog.CompletedAt = timestamppb.New(completedAt.Time)
		}
		jobLogs = append(jobLogs, &jobLog)
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	return jobLogs, nil
}

func (s *DBStore) CreatePuzzle(ctx context.Context, gameUUID string, turnNumber int32, answer *macondopb.GameEvent, authorUUID string,
	lexicon string, beforeText string, afterText string, tags []macondopb.PuzzleTag, generationId int, bucketIndex int32) error {

	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	gameID, err := models.New(tx).GetGameDBIDFromUUID(ctx, pgtype.Text{String: gameUUID, Valid: true})
	if err != nil {
		return err
	}

	authorId := pgtype.Int8{Valid: false}
	if authorUUID != "" {
		aid, err := models.New(tx).GetUserDBIDFromUUID(ctx, authorUUID)
		if err != nil {
			return err
		}
		authorId.Int64 = int64(aid)
		authorId.Valid = true
	}

	newRating := entity.NewDefaultRating(true)

	uuid := shortuuid.New()

	var id int
	err = tx.QueryRow(ctx, `INSERT INTO puzzles (uuid, game_id, turn_number, author_id, answer, lexicon, before_text, after_text, rating, generation_id, bucket_index, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NOW()) RETURNING id`,
		uuid, gameID, turnNumber, authorId, gameEventToAnswer(answer), lexicon, beforeText, afterText, newRating, generationId, bucketIndex).Scan(&id)
	if err != nil {
		return err
	}

	for _, tag := range tags {
		// Resolve the tag id first rather than inlining the lookup as a
		// subquery in the INSERT. A subquery that matches nothing yields NULL,
		// which surfaces as an opaque NOT NULL violation on puzzle_tags.tag_id
		// and gives no hint as to which tag is missing. macondo adds PuzzleTag
		// values from time to time, so name the culprit instead.
		var tagID int
		err := tx.QueryRow(ctx, `SELECT id FROM puzzle_tag_titles WHERE tag_title = $1`, tag.String()).Scan(&tagID)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("unknown puzzle tag %q; add it to puzzle_tag_titles in a migration", tag.String())
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO puzzle_tags(tag_id, puzzle_id) VALUES ($1, $2)`, tagID, id)
		if err != nil {
			return err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}

	return err
}

func (s *DBStore) GetStartPuzzleId(ctx context.Context, userUUID string, lexicon string, ratingKey entity.VariantKey) (string, puzzle_service.PuzzleQueryResult, error) {
	var pqr puzzle_service.PuzzleQueryResult
	tx, err := s.dbPool.BeginTx(ctx, common.RepeatableReadTxOptions)
	if err != nil {
		return "", pqr, err
	}
	defer tx.Rollback(ctx)

	var startPuzzleUUID string
	if userUUID == "" {
		startPuzzleUUID, err = getRandomPuzzleUUID(ctx, tx, lexicon, nil)
		pqr = puzzle_service.PuzzleQueryResult_RANDOM
		if err != nil {
			return "", pqr, err
		}
	} else {
		uid, err := models.New(tx).GetUserDBIDFromUUID(ctx, userUUID)
		if err != nil {
			log.Err(err).Msg("get-user-dbid")
			return "", pqr, err
		}

		getNext := false
		var pid int
		status := &pgtype.Bool{}
		// This query gets the most recently updated puzzle for this lexicon.
		// It walks idx_puzzle_attempts_user_updated back from the newest
		// attempt and stops at the first one in the lexicon. A join rather
		// than a subquery on puzzles, so the planner can see from the lexicon
		// statistics how soon that is; otherwise it may read and sort every
		// attempt the player has made (15k for the heaviest player).
		err = tx.QueryRow(ctx, `
			SELECT pa.puzzle_id, pa.correct FROM puzzle_attempts pa
			JOIN puzzles p ON p.id = pa.puzzle_id
			WHERE pa.user_id = $1 AND p.lexicon = $2 AND p.valid
			ORDER BY pa.updated_at DESC LIMIT 1`, uid, lexicon).Scan(&pid, status)
		if err == pgx.ErrNoRows {
			// User has not seen any puzzles, just get the next puzzle
			getNext = true
		} else if err != nil {
			log.Err(err).Msg("error-init-query")
			return "", pqr, err
		}

		// If the user has not seen any puzzles
		// or they solved or gave up on the last puzzle,
		// give the user a new puzzle
		if getNext || status.Valid {
			startPuzzleUUID, pqr, err = getNextClosestRatingPuzzleId(ctx, tx, userUUID, lexicon, ratingKey)
			if err != nil {
				return "", pqr, err
			}
		} else {
			// Continue a puzzle if we haven't solved it yet.
			err = tx.QueryRow(ctx, `SELECT uuid FROM puzzles WHERE id = $1`, pid).Scan(&startPuzzleUUID)
			pqr = puzzle_service.PuzzleQueryResult_START
			if err != nil {
				log.Err(err).Msg("error-scanning")
				return "", pqr, err
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return "", pqr, err
	}

	return startPuzzleUUID, pqr, nil
}

func (s *DBStore) GetNextPuzzleId(ctx context.Context, userUUID string, lexicon string) (string, puzzle_service.PuzzleQueryResult, error) {
	var pqr puzzle_service.PuzzleQueryResult
	tx, err := s.dbPool.BeginTx(ctx, common.RepeatableReadReadOnlyTxOptions)
	if err != nil {
		return "", pqr, err
	}
	defer tx.Rollback(ctx)

	var nextPuzzleUUID string

	if userUUID == "" {
		nextPuzzleUUID, err = getRandomPuzzleUUID(ctx, tx, lexicon, nil)
		pqr = puzzle_service.PuzzleQueryResult_RANDOM
		if err != nil {
			return "", pqr, err
		}
	} else {
		nextPuzzleUUID, pqr, err = getNextPuzzleId(ctx, tx, userUUID, lexicon)
		if err != nil {
			return "", pqr, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return "", pqr, err
	}

	return nextPuzzleUUID, pqr, nil
}

func (s *DBStore) GetNextClosestRatingPuzzleId(ctx context.Context, userId string, lexicon string, ratingKey entity.VariantKey) (string, puzzle_service.PuzzleQueryResult, error) {
	var pqr puzzle_service.PuzzleQueryResult
	tx, err := s.dbPool.BeginTx(ctx, common.RepeatableReadTxOptions)
	if err != nil {
		return "", pqr, err
	}
	defer tx.Rollback(ctx)

	uuid, pqr, err := getNextClosestRatingPuzzleId(ctx, tx, userId, lexicon, ratingKey)
	if err != nil {
		return "", pqr, err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", pqr, err
	}

	return uuid, pqr, nil
}

func (s *DBStore) GetPuzzle(ctx context.Context, userUUID string, puzzleUUID string) (*macondopb.GameHistory, string, int32, *bool, time.Time, time.Time, *entity.SingleRating, *entity.SingleRating, error) {
	src, found, err := s.readGameSource(ctx, puzzleUUID)
	if err != nil {
		return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, err
	}
	if !found {
		return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, entity.NewWooglesError(ipc.WooglesError_PUZZLE_GET_PUZZLE_UUID_NOT_FOUND, userUUID, puzzleUUID)
	}
	hist, err := s.gameHistory(ctx, src)
	if err != nil {
		return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, err
	}
	if len(hist.Players) < 2 {
		return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, fmt.Errorf("history has less than two players for puzzle %s", puzzleUUID)
	}

	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, err
	}
	defer tx.Rollback(ctx)

	userLoggedIn := userUUID != ""
	attemptExists := false
	attempts := int32(0)
	var status *bool
	firstAttemptTime := time.Time{}
	lastAttemptTime := time.Time{}
	var newPuzzleRating *entity.SingleRating
	var newUserRating *entity.SingleRating
	var uid int64

	if userLoggedIn {
		_, attemptExists, attempts, status, firstAttemptTime, lastAttemptTime, newPuzzleRating, newUserRating, uid, err = getAttempts(ctx, tx, userUUID, puzzleUUID)
		if err != nil {
			return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, err
		}
	}

	var gameId int
	var turnNumber int
	var beforeText string
	var pid int64

	err = tx.QueryRow(ctx, `SELECT id, game_id, turn_number, before_text FROM puzzles WHERE uuid = $1`, puzzleUUID).Scan(&pid, &gameId, &turnNumber, &beforeText)
	if err == pgx.ErrNoRows {
		return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, entity.NewWooglesError(ipc.WooglesError_PUZZLE_GET_PUZZLE_UUID_NOT_FOUND, userUUID, puzzleUUID)
	}
	if err != nil {
		return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, err
	}

	// Create the puzzle attempt if it does not exist
	// attemptExists will also be true if the user is not logged in
	if userLoggedIn {
		if attemptExists {
			result, err := tx.Exec(ctx, `UPDATE puzzle_attempts SET updated_at = NOW() WHERE puzzle_id = $1 AND user_id = $2`, pid, uid)
			rowsAffected := result.RowsAffected()
			if err != nil {
				return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, err
			}
			if rowsAffected != 1 {
				return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, entity.NewWooglesError(ipc.WooglesError_PUZZLE_GET_PUZZLE_UPDATE_ATTEMPT, userUUID, puzzleUUID)
			}
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO puzzle_attempts (puzzle_id, user_id, attempts, created_at, updated_at) VALUES ($1, $2, $3, NOW(), NOW()) ON CONFLICT (puzzle_id, user_id) DO UPDATE SET updated_at = NOW()`, pid, uid, 0)
			if err != nil {
				return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, err
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, "", -1, nil, time.Time{}, time.Time{}, nil, nil, err
	}

	puzzleEvent := hist.Events[turnNumber]

	hist.Events = hist.Events[:turnNumber]
	// Set LastKnownRacks to make history valid.
	hist.LastKnownRacks = []string{"", ""}
	hist.LastKnownRacks[puzzleEvent.PlayerIndex] = puzzleEvent.Rack
	hist.OriginalGcg = ""
	hist.IdAuth = ""
	hist.Uid = ""

	sanitizeHistory(hist)

	return hist, beforeText, attempts, status, firstAttemptTime, lastAttemptTime, newPuzzleRating, newUserRating, nil
}

func (s *DBStore) GetPreviousPuzzleId(ctx context.Context, userUUID string, puzzleUUID string) (string, error) {
	tx, err := s.dbPool.BeginTx(ctx, common.RepeatableReadReadOnlyTxOptions)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	pid, err := models.New(tx).GetPuzzleDBIDFromUUID(ctx, puzzleUUID)
	if err != nil {
		return "", err
	}

	uid, err := models.New(tx).GetUserDBIDFromUUID(ctx, userUUID)
	if err != nil {
		return "", err
	}

	var currentPuzzleUpdatedTime time.Time
	err = tx.QueryRow(ctx, `SELECT updated_at FROM puzzle_attempts WHERE puzzle_id = $1 AND user_id = $2`, pid, uid).Scan(&currentPuzzleUpdatedTime)
	if err == pgx.ErrNoRows {
		return "", entity.NewWooglesError(ipc.WooglesError_PUZZLE_GET_PREVIOUS_PUZZLE_NO_ATTEMPTS, userUUID, puzzleUUID)
	}
	if err != nil {
		return "", err
	}

	var previousPid int
	err = tx.QueryRow(ctx, `SELECT puzzle_id FROM puzzle_attempts WHERE user_id = $1 AND updated_at <= $2 AND puzzle_id != $3 ORDER BY updated_at DESC LIMIT 1`, uid, currentPuzzleUpdatedTime, pid).Scan(&previousPid)
	if err == pgx.ErrNoRows {
		return "", entity.NewWooglesError(ipc.WooglesError_PUZZLE_GET_PREVIOUS_PUZZLE_ATTEMPT_NOT_FOUND, userUUID, puzzleUUID)
	}
	if err != nil {
		return "", err
	}

	var previousPuzzleUUID string
	err = tx.QueryRow(ctx, `SELECT uuid FROM puzzles WHERE id = $1`, previousPid).Scan(&previousPuzzleUUID)
	if err != nil {
		return "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", err
	}

	return previousPuzzleUUID, nil
}

func (s *DBStore) GetAnswer(ctx context.Context, puzzleUUID string) (*macondopb.GameEvent, string, int32, string, *ipc.GameRequest, *entity.SingleRating, error) {
	tx, err := s.dbPool.BeginTx(ctx, common.ReadOnlyTxOptions)
	if err != nil {
		return nil, "", -1, "", nil, nil, err
	}
	defer tx.Rollback(ctx)
	var ans *answer
	var rat *entity.SingleRating
	var afterText string
	var gameId int
	var turnNumber int32

	err = tx.QueryRow(ctx, `SELECT answer, rating, after_text, game_id, turn_number FROM puzzles WHERE uuid = $1`, puzzleUUID).Scan(&ans, &rat, &afterText, &gameId, &turnNumber)
	if err == pgx.ErrNoRows {
		return nil, "", -1, "", nil, nil, entity.NewWooglesError(ipc.WooglesError_PUZZLE_GET_ANSWER_PUZZLE_UUID_NOT_FOUND, puzzleUUID)
	}
	if err != nil {
		return nil, "", -1, "", nil, nil, err
	}

	req, gameUUID, err := gameRequest(ctx, tx, gameId)
	if err != nil {
		return nil, "", -1, "", nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, "", -1, "", nil, nil, err
	}
	return answerToGameEvent(ans), gameUUID, turnNumber, afterText, req, rat, nil
}

func (s *DBStore) SubmitAnswer(ctx context.Context, userUUID string, ratingKey entity.VariantKey,
	newUserRating *entity.SingleRating, puzzleUUID string, newPuzzleRating *entity.SingleRating, userIsCorrect bool, showSolution bool) error {

	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	pid, err := models.New(tx).GetPuzzleDBIDFromUUID(ctx, puzzleUUID)
	if err != nil {
		return err
	}

	uid32, err := models.New(tx).GetUserDBIDFromUUID(ctx, userUUID)
	if err != nil {
		return err
	}
	uid := int64(uid32)

	newCorrectOption := &pgtype.Bool{}
	// Consider the puzzle completed if the user
	// has gotten the answer correct or has given up
	// by requesting the solution
	if userIsCorrect || showSolution {
		newCorrectOption.Valid = true
		// Only consider the user correct if they did
		// not request the solution
		newCorrectOption.Bool = userIsCorrect && !showSolution
	}

	if newUserRating != nil && newPuzzleRating != nil {
		result, err := tx.Exec(ctx, `UPDATE puzzles SET rating = $1 WHERE id = $2`, newPuzzleRating, pid)
		if err != nil {
			return err
		}

		rowsAffected := result.RowsAffected()
		if err != nil {
			return err
		}
		if rowsAffected != 1 {
			return entity.NewWooglesError(ipc.WooglesError_PUZZLE_SUBMIT_ANSWER_PUZZLE_ID_NOT_FOUND, userUUID, puzzleUUID)
		}

		err = common.UpdateUserRating(ctx, tx, uid, ratingKey, newUserRating)
		if err != nil {
			return err
		}

		attempts := 1

		if showSolution {
			attempts = 0
		}

		result, err = tx.Exec(ctx, `UPDATE puzzle_attempts SET correct = $1, attempts = $2, new_user_rating = $3, new_puzzle_rating = $4, created_at = NOW(), updated_at = NOW() WHERE puzzle_id = $5 AND user_id = $6`,
			newCorrectOption, attempts, newUserRating, newPuzzleRating, pid, uid)

		rowsAffected = result.RowsAffected()
		if err != nil {
			return err
		}
		if rowsAffected != 1 {
			return entity.NewWooglesError(ipc.WooglesError_PUZZLE_SUBMIT_ANSWER_PUZZLE_ATTEMPT_NOT_FOUND, userUUID, puzzleUUID)
		}
	} else {
		// Update the attempt if the puzzle is not complete
		oldCorrectOption := &pgtype.Bool{}
		err = tx.QueryRow(ctx, `SELECT correct FROM puzzle_attempts WHERE puzzle_id = $1 AND user_id = $2 FOR UPDATE`, pid, uid).Scan(oldCorrectOption)
		if err != nil {
			return err
		}

		if !oldCorrectOption.Valid {
			result, err := tx.Exec(ctx, `UPDATE puzzle_attempts SET correct = $1 WHERE puzzle_id = $2 AND user_id = $3`, newCorrectOption, pid, uid)
			if err != nil {
				return err
			}

			rowsAffected := result.RowsAffected()
			if err != nil {
				return err
			}
			if rowsAffected != 1 {
				return entity.NewWooglesError(ipc.WooglesError_PUZZLE_SUBMIT_ANSWER_SET_CORRECT, userUUID, puzzleUUID)
			}

			if !showSolution {
				result, err := tx.Exec(ctx, `UPDATE puzzle_attempts SET attempts = attempts + 1, updated_at = NOW() WHERE puzzle_id = $1 AND user_id = $2`, pid, uid)
				if err != nil {
					return err
				}
				rowsAffected := result.RowsAffected()
				if err != nil {
					return err
				}
				if rowsAffected != 1 {
					entity.NewWooglesError(ipc.WooglesError_PUZZLE_SUBMIT_ANSWER_SET_ATTEMPTS, userUUID, puzzleUUID)
				}
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}

	return nil
}

func (s *DBStore) GetUserRating(ctx context.Context, userID string, ratingKey entity.VariantKey) (*entity.SingleRating, error) {
	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	sr, err := getUserRating(ctx, tx, userID, ratingKey)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return sr, nil
}

func (s *DBStore) SetPuzzleVote(ctx context.Context, userID string, puzzleID string, vote int) error {
	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	pid, err := models.New(tx).GetPuzzleDBIDFromUUID(ctx, puzzleID)
	if err != nil {
		return err
	}

	uid, err := models.New(tx).GetUserDBIDFromUUID(ctx, userID)
	if err != nil {
		return err
	}

	rowsAffected, err := s.queries.WithTx(tx).UpsertPuzzleVote(ctx, models.UpsertPuzzleVoteParams{
		PuzzleID: int64(pid),
		UserID:   int64(uid),
		Vote:     pgtype.Int4{Int32: int32(vote), Valid: true},
	})
	if err != nil {
		return err
	}
	if rowsAffected != 1 {
		return entity.NewWooglesError(ipc.WooglesError_PUZZLE_SET_PUZZLE_VOTE_ID_NOT_FOUND, userID, puzzleID)
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}

	return err
}

func (s *DBStore) GetAttempts(ctx context.Context, userUUID string, puzzleUUID string) (bool, bool, int32, *bool, time.Time, time.Time, *entity.SingleRating, *entity.SingleRating, error) {
	tx, err := s.dbPool.BeginTx(ctx, common.DefaultTxOptions)
	if err != nil {
		return false, false, -1, nil, time.Time{}, time.Time{}, nil, nil, err
	}
	defer tx.Rollback(ctx)

	rated, attemptExists, attempts, status, firstAttemptTime, lastAttemptTime, newPuzzleRating, newUserRating, _, err := getAttempts(ctx, tx, userUUID, puzzleUUID)
	if err != nil {
		return false, false, -1, nil, time.Time{}, time.Time{}, nil, nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return false, false, -1, nil, time.Time{}, time.Time{}, nil, nil, err
	}

	return rated, attemptExists, attempts, status, firstAttemptTime, lastAttemptTime, newPuzzleRating, newUserRating, nil
}

func (s *DBStore) GetJobInfo(ctx context.Context, genId int) (time.Time, time.Time, time.Duration, *bool, *string, int, int, [][]int, error) {
	tx, err := s.dbPool.BeginTx(ctx, common.RepeatableReadReadOnlyTxOptions)
	if err != nil {
		return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, err
	}
	defer tx.Rollback(ctx)

	var createdAtTime pgtype.Timestamptz
	var completedAtTime pgtype.Timestamptz
	fulfilled := &pgtype.Bool{}
	errorStatus := &pgtype.Text{}
	err = tx.QueryRow(ctx, `SELECT created_at, completed_at, fulfilled, error_status FROM puzzle_generation_logs WHERE id = $1`, genId).Scan(&createdAtTime, &completedAtTime, fulfilled, errorStatus)
	if err == pgx.ErrNoRows {
		return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, fmt.Errorf("row not found while calculating job duration: %d", genId)
	}
	if err != nil {
		return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, err
	}

	fo := false
	fulfilledOption := &fo
	if fulfilled.Valid {
		*fulfilledOption = fulfilled.Bool
	} else {
		fulfilledOption = nil
	}
	eso := ""
	errorStatusOption := &eso
	if errorStatus.Valid {
		*errorStatusOption = errorStatus.String
	} else {
		errorStatusOption = nil
	}

	rows, err := tx.Query(ctx, `SELECT bucket_index, COUNT(*) FROM puzzles WHERE generation_id = $1 GROUP BY bucket_index ORDER BY bucket_index ASC`, genId)
	if err == pgx.ErrNoRows {
		return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, fmt.Errorf("no rows found for generation_id: %d", genId)
	}
	if err != nil {
		return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, err
	}
	bucketResults := [][]int{}
	for rows.Next() {
		var bucketIndex int
		var numPuzzles int
		if err := rows.Scan(&bucketIndex, &numPuzzles); err != nil {
			rows.Close()
			return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, err
		}
		bucketResults = append(bucketResults, []int{bucketIndex, numPuzzles})
	}

	rows.Close()

	numTotalPuzzles := 0
	breakdowns := [][]int{}
	for i := 0; i < len(bucketResults); i++ {
		bucketIndex := bucketResults[i][0]
		numPuzzles := bucketResults[i][1]
		var numGames int
		err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM (SELECT DISTINCT game_id FROM puzzles WHERE generation_id = $1 AND bucket_index = $2) as unique_games`, genId, bucketIndex).Scan(&numGames)
		if err != nil {
			return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, err
		}
		breakdowns = append(breakdowns, []int{bucketIndex, numPuzzles, numGames})
		numTotalPuzzles += numPuzzles
	}

	var numTotalGames int
	err = tx.QueryRow(ctx, `SELECT COUNT(*) FROM (SELECT DISTINCT game_id FROM puzzles WHERE generation_id = $1) as unique_games`, genId).Scan(&numTotalGames)
	if err != nil {
		return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return time.Time{}, time.Time{}, -1, nil, nil, -1, -1, nil, err
	}

	return createdAtTime.Time, completedAtTime.Time, completedAtTime.Time.Sub(createdAtTime.Time), fulfilledOption, errorStatusOption, numTotalPuzzles, numTotalGames, breakdowns, nil
}

func (s *DBStore) GetPotentialPuzzleGames(ctx context.Context, time1, time2 time.Time,
	limit int, lexicon string, avoidBots bool) ([]pgtype.Text, error) {

	if avoidBots {
		ids, err := s.queries.GetPotentialPuzzleGamesAvoidBots(ctx, models.GetPotentialPuzzleGamesAvoidBotsParams{
			CreatedAt:   pgtype.Timestamptz{Valid: true, Time: time1},
			CreatedAt_2: pgtype.Timestamptz{Valid: true, Time: time2},
			Column3:     lexicon,
			Limit:       int32(limit),
			Offset:      0,
		})
		return ids, err
	}
	ids, err := s.queries.GetPotentialPuzzleGames(ctx, models.GetPotentialPuzzleGamesParams{
		CreatedAt:   pgtype.Timestamptz{Valid: true, Time: time1},
		CreatedAt_2: pgtype.Timestamptz{Valid: true, Time: time2},
		Column3:     lexicon,
		Limit:       int32(limit),
		Offset:      0,
	})
	return ids, err
}

func getUserRating(ctx context.Context, tx pgx.Tx, userID string, ratingKey entity.VariantKey) (*entity.SingleRating, error) {
	uid32, err := models.New(tx).GetUserDBIDFromUUID(ctx, userID)
	if err != nil {
		return nil, err
	}

	sr, err := common.GetUserRating(ctx, tx, int64(uid32), ratingKey)
	if err != nil {
		return nil, err
	}
	return sr, nil
}

func getAttempts(ctx context.Context, tx pgx.Tx, userUUID string, puzzleUUID string) (bool, bool, int32, *bool, time.Time, time.Time, *entity.SingleRating, *entity.SingleRating, int64, error) {
	pid, err := models.New(tx).GetPuzzleDBIDFromUUID(ctx, puzzleUUID)
	if err != nil {
		return false, false, -1, nil, time.Time{}, time.Time{}, nil, nil, -1, err
	}

	uid32, err := models.New(tx).GetUserDBIDFromUUID(ctx, userUUID)
	if err != nil {
		return false, false, -1, nil, time.Time{}, time.Time{}, nil, nil, -1, err
	}
	uid := int64(uid32)

	var attempts int32
	correct := &pgtype.Bool{}
	var firstAttemptTime time.Time
	var lastAttemptTime time.Time
	var newPuzzleRating *entity.SingleRating
	var newUserRating *entity.SingleRating

	err = tx.QueryRow(ctx, `SELECT attempts, correct, created_at, updated_at, new_puzzle_rating, new_user_rating FROM puzzle_attempts WHERE user_id = $1 AND puzzle_id = $2`, uid, pid).Scan(&attempts, correct, &firstAttemptTime, &lastAttemptTime, &newPuzzleRating, &newUserRating)
	attemptExists := err != pgx.ErrNoRows
	if err != nil && attemptExists {
		return false, false, -1, nil, time.Time{}, time.Time{}, nil, nil, -1, err
	}
	if newPuzzleRating == nil || newUserRating == nil {
		newUserRating, newPuzzleRating, err = getCurrentRatings(ctx, tx, uid, puzzleUUID)
		if err != nil {
			return false, false, -1, nil, time.Time{}, time.Time{}, nil, nil, -1, err
		}
	}

	var userWasCorrect bool
	status := &userWasCorrect

	if correct.Valid {
		*status = correct.Bool
	} else {
		status = nil
	}

	return attempts != 0 || status != nil, attemptExists, attempts, status, firstAttemptTime, lastAttemptTime, newPuzzleRating, newUserRating, uid, nil
}

func getCurrentRatings(ctx context.Context, tx pgx.Tx, userDBID int64, puzzleUUID string) (*entity.SingleRating, *entity.SingleRating, error) {
	var lexicon string
	var currentPuzzleRating *entity.SingleRating
	var currentUserRating *entity.SingleRating
	err := tx.QueryRow(ctx, `SELECT rating, lexicon FROM puzzles WHERE uuid = $1`, puzzleUUID).Scan(&currentPuzzleRating, &lexicon)
	if err != nil {
		return nil, nil, err
	}
	currentUserRating, err = common.GetUserRating(ctx, tx, userDBID, entity.LexiconToPuzzleVariantKey(lexicon))
	if err != nil {
		return nil, nil, err
	}
	return currentUserRating, currentPuzzleRating, nil
}

func getNextClosestRatingPuzzleId(ctx context.Context, tx pgx.Tx, userId string, lexicon string, ratingKey entity.VariantKey) (string, puzzle_service.PuzzleQueryResult, error) {
	var err error
	var puzzleUUID string
	var pqr puzzle_service.PuzzleQueryResult
	if userId == "" {
		puzzleUUID, err = getRandomPuzzleUUID(ctx, tx, lexicon, nil)
		pqr = puzzle_service.PuzzleQueryResult_RANDOM
		if err != nil {
			return "", pqr, err
		}
	} else {
		userRating, err := getUserRating(ctx, tx, userId, ratingKey)
		if err != nil {
			return "", pqr, err
		}
		userDBID32, err := models.New(tx).GetUserDBIDFromUUID(ctx, userId)
		if err != nil {
			return "", pqr, err
		}
		userDBID := int64(userDBID32)

		queryTemplate := `SELECT uuid
		FROM  ((SELECT uuid,
					   rating -> 'r' AS puzzle_rating
				FROM   puzzles
				WHERE  lexicon = $2
					   AND id NOT IN (SELECT puzzle_id
									  FROM   puzzle_attempts
									  WHERE  user_id = $1 %s)
					   AND ( rating -> 'r' ) :: FLOAT >= $3
					   AND valid
				ORDER  BY ( rating -> 'r' ) :: FLOAT
				LIMIT  1)
			   UNION ALL
			   (SELECT uuid,
					   rating -> 'r' AS rating
				FROM   puzzles
				WHERE  lexicon = $2
					   AND id NOT IN (SELECT puzzle_id
									  FROM   puzzle_attempts
									  WHERE  user_id = $1 %s)
					   AND ( rating -> 'r' ) :: FLOAT < $3
					   AND valid
				ORDER  BY ( rating -> 'r' ) :: FLOAT DESC
				LIMIT  1)) AS rating_query
		ORDER  BY ABS(( $3 ) :: FLOAT - ( puzzle_rating ) :: FLOAT)
		LIMIT  1 `

		unseenQuery := fmt.Sprintf(queryTemplate, UnseenCondition, UnseenCondition)
		pqr = puzzle_service.PuzzleQueryResult_UNSEEN
		err = tx.QueryRow(ctx, unseenQuery, userDBID, lexicon, userRating.Rating).Scan(&puzzleUUID)
		if err == pgx.ErrNoRows {
			// Get a puzzle that the user skipped
			unratedQuery := fmt.Sprintf(queryTemplate, UnratedCondition, UnratedCondition)
			pqr = puzzle_service.PuzzleQueryResult_UNRATED
			err = tx.QueryRow(ctx, unratedQuery, userDBID, lexicon, userRating.Rating).Scan(&puzzleUUID)
		}
		if err == pgx.ErrNoRows {
			// Get a puzzle that the user hasn't answered
			unansweredQuery := fmt.Sprintf(queryTemplate, UnansweredCondition, UnansweredCondition)
			pqr = puzzle_service.PuzzleQueryResult_UNFINISHED
			err = tx.QueryRow(ctx, unansweredQuery, userDBID, lexicon, userRating.Rating).Scan(&puzzleUUID)
		}

		// The user has answered all available puzzles.
		// Return any random puzzle

		if err == pgx.ErrNoRows {
			puzzleUUID, err = getRandomPuzzleUUID(ctx, tx, lexicon, nil)
			pqr = puzzle_service.PuzzleQueryResult_EXHAUSTED
		}
		if err != nil {
			return "", pqr, err
		}
	}

	return puzzleUUID, pqr, nil
}

func getNextPuzzleId(ctx context.Context, tx pgx.Tx, userUUID string, lexicon string) (string, puzzle_service.PuzzleQueryResult, error) {
	var pqr puzzle_service.PuzzleQueryResult
	uid, err := models.New(tx).GetUserDBIDFromUUID(ctx, userUUID)
	if err != nil {
		return "", pqr, err
	}

	randomId, err := getRandomPuzzleDBID(ctx, tx)
	if err != nil {
		return "", pqr, err
	}
	if !randomId.Valid {
		return "", pqr, entity.NewWooglesError(ipc.WooglesError_PUZZLE_GET_RANDOM_PUZZLE_ID_NOT_FOUND, userUUID, lexicon)
	}

	gtQueryTemplate := `
		SELECT uuid FROM puzzles WHERE lexicon = $1
			AND valid
			AND id NOT IN (SELECT puzzle_id FROM puzzle_attempts WHERE user_id = $2 %s)
			AND id > $3
			ORDER BY id LIMIT 1`
	lteQueryTemplate := `
		SELECT uuid FROM puzzles WHERE lexicon = $1
			AND valid
			AND id NOT IN (SELECT puzzle_id FROM puzzle_attempts WHERE user_id = $2 %s)
			AND id <= $3
			ORDER BY id DESC LIMIT 1`
	gtUnseenQuery := fmt.Sprintf(gtQueryTemplate, UnseenCondition)
	var puzzleUUID string
	err = tx.QueryRow(ctx, gtUnseenQuery, lexicon, uid, randomId.Int64).Scan(&puzzleUUID)
	pqr = puzzle_service.PuzzleQueryResult_UNSEEN
	if err == pgx.ErrNoRows {
		// Try again, but looking before the id instead
		lteUnseenQuery := fmt.Sprintf(lteQueryTemplate, UnseenCondition)
		err = tx.QueryRow(ctx, lteUnseenQuery, lexicon, uid, randomId.Int64).Scan(&puzzleUUID)
	}
	// Get a random puzzle that the user skipped
	if err == pgx.ErrNoRows {
		gtUnratedQuery := fmt.Sprintf(gtQueryTemplate, UnratedCondition)
		err = tx.QueryRow(ctx, gtUnratedQuery, lexicon, uid, randomId.Int64).Scan(&puzzleUUID)
		pqr = puzzle_service.PuzzleQueryResult_UNRATED
	}
	if err == pgx.ErrNoRows {
		lteUnratedQuery := fmt.Sprintf(lteQueryTemplate, UnratedCondition)
		err = tx.QueryRow(ctx, lteUnratedQuery, lexicon, uid, randomId.Int64).Scan(&puzzleUUID)
		pqr = puzzle_service.PuzzleQueryResult_UNRATED
	}
	// Get a random puzzle that the user has not answered
	if err == pgx.ErrNoRows {
		gtUnansweredQuery := fmt.Sprintf(gtQueryTemplate, UnansweredCondition)
		err = tx.QueryRow(ctx, gtUnansweredQuery, lexicon, uid, randomId.Int64).Scan(&puzzleUUID)
		pqr = puzzle_service.PuzzleQueryResult_UNFINISHED
	}
	if err == pgx.ErrNoRows {
		lteUnansweredQuery := fmt.Sprintf(lteQueryTemplate, UnansweredCondition)
		err = tx.QueryRow(ctx, lteUnansweredQuery, lexicon, uid, randomId.Int64).Scan(&puzzleUUID)
		pqr = puzzle_service.PuzzleQueryResult_UNFINISHED
	}
	// The user has answered all available puzzles.
	// Return any random puzzle

	if err == pgx.ErrNoRows {
		puzzleUUID, err = getRandomPuzzleUUID(ctx, tx, lexicon, randomId)
		pqr = puzzle_service.PuzzleQueryResult_EXHAUSTED
		if err != nil {
			return "", pqr, err
		}
	} else if err != nil {
		return "", pqr, err
	}

	return puzzleUUID, pqr, nil
}

func getRandomPuzzleUUID(ctx context.Context, tx pgx.Tx, lexicon string, randomId *pgtype.Int8) (string, error) {
	var err error
	if randomId == nil {
		randomId, err = getRandomPuzzleDBID(ctx, tx)
		if err != nil {
			return "", err
		}
	}
	var puzzleUUID string
	err = tx.QueryRow(ctx, `
		SELECT uuid FROM puzzles WHERE lexicon = $1
			AND valid
			AND id > $2
			ORDER BY id LIMIT 1`, lexicon, randomId.Int64).Scan(&puzzleUUID)
	if err == pgx.ErrNoRows {
		err = tx.QueryRow(ctx, `
			SELECT uuid FROM puzzles WHERE lexicon = $1 AND valid AND id <= $2 ORDER BY id DESC LIMIT 1`, lexicon, randomId.Int64).Scan(&puzzleUUID)
	}
	if err == pgx.ErrNoRows {
		return "", entity.NewWooglesError(ipc.WooglesError_PUZZLE_GET_RANDOM_PUZZLE_NOT_FOUND, "", lexicon)
	} else if err != nil {
		return "", err
	}
	return puzzleUUID, nil
}

func getRandomPuzzleDBID(ctx context.Context, tx pgx.Tx) (*pgtype.Int8, error) {
	var id pgtype.Int8
	err := tx.QueryRow(ctx, "SELECT FLOOR(RANDOM() * MAX(id)) FROM puzzles").Scan(&id)
	return &id, err
}

func sanitizeHistory(hist *macondopb.GameHistory) {
	hist.Players[0].Nickname = commontest.DefaultPlayerOneInfo.Nickname
	hist.Players[0].RealName = commontest.DefaultPlayerOneInfo.FullName
	hist.Players[0].UserId = commontest.DefaultPlayerOneInfo.UserId
	hist.Players[1].Nickname = commontest.DefaultPlayerTwoInfo.Nickname
	hist.Players[1].RealName = commontest.DefaultPlayerTwoInfo.FullName
	hist.Players[1].UserId = commontest.DefaultPlayerTwoInfo.UserId
}

func gameEventToAnswer(evt *macondopb.GameEvent) *answer {
	return &answer{
		EventType:   int32(evt.Type),
		Row:         evt.Row,
		Column:      evt.Column,
		Direction:   int32(evt.Direction),
		Position:    evt.Position,
		PlayedTiles: evt.PlayedTiles,
		Exchanged:   evt.Exchanged,
		Score:       evt.Score,
		IsBingo:     evt.IsBingo,
	}
}

func answerToGameEvent(a *answer) *macondopb.GameEvent {
	return &macondopb.GameEvent{
		Type:        macondopb.GameEvent_Type(a.EventType),
		Row:         a.Row,
		Column:      a.Column,
		Direction:   macondopb.GameEvent_Direction(a.Direction),
		Position:    a.Position,
		PlayedTiles: a.PlayedTiles,
		Exchanged:   a.Exchanged,
		Score:       a.Score,
		IsBingo:     a.IsBingo,
	}
}

func AnswerBytesToGameEvent(abts []byte) (*macondopb.GameEvent, error) {
	a := &answer{}
	err := json.Unmarshal(abts, a)
	if err != nil {
		return nil, err
	}
	return answerToGameEvent(a), nil
}
