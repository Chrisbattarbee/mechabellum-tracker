package tracker

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

func OpenStore(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
	}
	for _, pragma := range pragmas {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	store := &Store{db: db}
	if err := store.initSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := store.ensureLocalAccount(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) DB() *sql.DB {
	return s.db
}

func (s *Store) initSchema(ctx context.Context) error {
	schema := []string{
		`CREATE TABLE IF NOT EXISTS accounts (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			platform_id TEXT NOT NULL DEFAULT '',
			game_user_id TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL DEFAULT '',
			current_elo_duel INTEGER,
			current_elo_team INTEGER,
			current_elo_chaos INTEGER,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS matches (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			local_account_id INTEGER NOT NULL,
			record_key TEXT NOT NULL,
			battle_id TEXT NOT NULL DEFAULT '',
			replay_path TEXT NOT NULL DEFAULT '',
			played_at INTEGER NOT NULL,
			mode TEXT NOT NULL,
			raw_mode TEXT NOT NULL DEFAULT '',
			mmr_mode TEXT NOT NULL DEFAULT '',
			result TEXT NOT NULL DEFAULT 'unknown',
			points_delta INTEGER NOT NULL DEFAULT 0,
			elo_delta INTEGER,
			mmr_after INTEGER,
			map_id INTEGER NOT NULL DEFAULT 0,
			season INTEGER NOT NULL DEFAULT 0,
			is_fun INTEGER NOT NULL DEFAULT 0,
			participant_count INTEGER NOT NULL DEFAULT 0,
			winner_team INTEGER,
			source_log_path TEXT NOT NULL DEFAULT '',
			source_kind TEXT NOT NULL DEFAULT 'log',
			raw_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(local_account_id, record_key),
			FOREIGN KEY(local_account_id) REFERENCES accounts(id)
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS matches_battle_id_local_unique
			ON matches(local_account_id, battle_id)
			WHERE battle_id <> '';`,
		`CREATE TABLE IF NOT EXISTS participants (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			match_id INTEGER NOT NULL,
			user_id TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL,
			seat_index INTEGER,
			team INTEGER,
			role TEXT NOT NULL,
			is_local INTEGER NOT NULL DEFAULT 0,
			source TEXT NOT NULL DEFAULT '',
			raw_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			FOREIGN KEY(match_id) REFERENCES matches(id) ON DELETE CASCADE
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS participants_unique_exact
			ON participants(match_id, is_local, role, user_id, display_name);`,
		`CREATE TABLE IF NOT EXISTS mmr_snapshots (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			match_id INTEGER NOT NULL,
			mode TEXT NOT NULL,
			played_at INTEGER NOT NULL,
			mmr INTEGER NOT NULL,
			source_log_path TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(match_id, mode),
			FOREIGN KEY(match_id) REFERENCES matches(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS ingest_state (
			path TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			last_offset INTEGER NOT NULL DEFAULT 0,
			size INTEGER NOT NULL DEFAULT 0,
			mod_time_ns INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		);`,
	}

	for _, stmt := range schema {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ensureLocalAccount(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO accounts (id, updated_at)
		VALUES (1, ?)
		ON CONFLICT(id) DO NOTHING
	`, nowUTC())
	return err
}

func (s *Store) LocalAccount(ctx context.Context) (LocalAccount, error) {
	var account LocalAccount
	var duel, team, chaos sql.NullInt64
	row := s.db.QueryRowContext(ctx, `
		SELECT id, platform_id, game_user_id, display_name, current_elo_duel, current_elo_team, current_elo_chaos
		FROM accounts
		WHERE id = 1
	`)
	if err := row.Scan(
		&account.ID,
		&account.PlatformID,
		&account.GameUserID,
		&account.DisplayName,
		&duel,
		&team,
		&chaos,
	); err != nil {
		return LocalAccount{}, err
	}
	if duel.Valid {
		value := int(duel.Int64)
		account.CurrentEloDuel = &value
	}
	if team.Valid {
		value := int(team.Int64)
		account.CurrentEloTeam = &value
	}
	if chaos.Valid {
		value := int(chaos.Int64)
		account.CurrentEloChaos = &value
	}
	return account, nil
}

func (s *Store) UpdateLocalIdentity(ctx context.Context, platformID, displayName string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE accounts
		SET platform_id = CASE WHEN ? <> '' THEN ? ELSE platform_id END,
		    display_name = CASE WHEN ? <> '' THEN ? ELSE display_name END,
		    updated_at = ?
		WHERE id = 1
	`, platformID, platformID, displayName, displayName, nowUTC())
	return err
}

func (s *Store) UpdateLocalGameIdentity(ctx context.Context, gameUserID, displayName string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE accounts
		SET game_user_id = CASE WHEN ? <> '' THEN ? ELSE game_user_id END,
		    display_name = CASE WHEN ? <> '' THEN ? ELSE display_name END,
		    updated_at = ?
		WHERE id = 1
	`, gameUserID, gameUserID, displayName, displayName, nowUTC())
	return err
}

func (s *Store) UpdateCurrentScores(ctx context.Context, scores ScoreUpdate) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE accounts
		SET current_elo_duel = COALESCE(?, current_elo_duel),
		    current_elo_team = COALESCE(?, current_elo_team),
		    current_elo_chaos = COALESCE(?, current_elo_chaos),
		    updated_at = ?
		WHERE id = 1
	`, nullableInt(scores.EloScore), nullableInt(scores.EloScore2v2), nullableInt(scores.EloScoreChaos), nowUTC())
	return err
}

func (s *Store) UpsertMatch(ctx context.Context, match NormalizedMatch) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	now := nowUTC()
	row := tx.QueryRowContext(ctx, `
		INSERT INTO matches (
			local_account_id, record_key, battle_id, replay_path, played_at, mode, raw_mode, mmr_mode,
			result, points_delta, elo_delta, mmr_after, map_id, season, is_fun, participant_count,
			winner_team, source_log_path, source_kind, raw_json, created_at, updated_at
		) VALUES (
			1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'log', ?, ?, ?
		)
		ON CONFLICT(local_account_id, record_key) DO UPDATE SET
			battle_id = CASE WHEN excluded.battle_id <> '' THEN excluded.battle_id ELSE matches.battle_id END,
			replay_path = CASE WHEN excluded.replay_path <> '' THEN excluded.replay_path ELSE matches.replay_path END,
			mode = CASE WHEN matches.mode = 'unknown' THEN excluded.mode ELSE matches.mode END,
			raw_mode = CASE WHEN excluded.raw_mode <> '' THEN excluded.raw_mode ELSE matches.raw_mode END,
			mmr_mode = CASE WHEN excluded.mmr_mode <> '' THEN excluded.mmr_mode ELSE matches.mmr_mode END,
			result = CASE WHEN matches.result = 'unknown' AND excluded.result <> '' THEN excluded.result ELSE matches.result END,
			points_delta = CASE WHEN excluded.points_delta <> 0 THEN excluded.points_delta ELSE matches.points_delta END,
			elo_delta = COALESCE(excluded.elo_delta, matches.elo_delta),
			mmr_after = COALESCE(excluded.mmr_after, matches.mmr_after),
			map_id = CASE WHEN excluded.map_id <> 0 THEN excluded.map_id ELSE matches.map_id END,
			season = CASE WHEN excluded.season <> 0 THEN excluded.season ELSE matches.season END,
			is_fun = excluded.is_fun,
			participant_count = CASE
				WHEN excluded.participant_count > matches.participant_count THEN excluded.participant_count
				ELSE matches.participant_count
			END,
			winner_team = COALESCE(excluded.winner_team, matches.winner_team),
			source_log_path = CASE WHEN excluded.source_log_path <> '' THEN excluded.source_log_path ELSE matches.source_log_path END,
			raw_json = CASE WHEN excluded.raw_json <> '' THEN excluded.raw_json ELSE matches.raw_json END,
			updated_at = excluded.updated_at
		RETURNING id
	`, match.RecordKey, match.BattleID, match.ReplayPath, match.PlayedAtUnix, match.Mode, match.RawMode, match.MMRMode,
		match.Result, match.PointsDelta, nullableInt(match.EloDelta), nullableInt(match.MMRAfter), match.MapID, match.Season,
		boolToInt(match.IsFun), match.ParticipantCount, nullableInt(match.WinnerTeam), match.SourceLogPath, match.RawJSON, now, now)

	var matchID int64
	if err = row.Scan(&matchID); err != nil {
		return 0, err
	}

	for _, participant := range match.Participants {
		if err = s.upsertParticipantTx(ctx, tx, matchID, participant); err != nil {
			return 0, err
		}
	}

	if match.MMRAfter != nil && match.MMRMode != "" {
		if err = s.upsertMMRSnapshotTx(ctx, tx, matchID, match.MMRMode, match.PlayedAtUnix, *match.MMRAfter, match.SourceLogPath); err != nil {
			return 0, err
		}
	}

	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return matchID, nil
}

func (s *Store) UpdateMatchWinner(ctx context.Context, matchID int64, winner int) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE matches
		SET winner_team = ?, updated_at = ?
		WHERE id = ?
	`, winner, nowUTC(), matchID)
	return err
}

func (s *Store) AttachReplay(ctx context.Context, matchID int64, battleID, replayPath string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE matches
		SET battle_id = CASE WHEN ? <> '' THEN ? ELSE battle_id END,
		    replay_path = CASE WHEN ? <> '' THEN ? ELSE replay_path END,
		    updated_at = ?
		WHERE id = ?
	`, battleID, battleID, replayPath, replayPath, nowUTC(), matchID)
	return err
}

func (s *Store) AttachReplayByBattleID(ctx context.Context, battleID, replayPath string) error {
	if battleID == "" || replayPath == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE matches
		SET replay_path = CASE WHEN replay_path = '' THEN ? ELSE replay_path END,
		    updated_at = ?
		WHERE battle_id = ?
	`, replayPath, nowUTC(), battleID)
	return err
}

func (s *Store) UpdateMMRAfter(ctx context.Context, matchID int64, mmrMode string, mmr int, playedAt int64, sourceLogPath string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err = tx.ExecContext(ctx, `
		UPDATE matches
		SET mmr_after = ?, updated_at = ?
		WHERE id = ?
	`, mmr, nowUTC(), matchID); err != nil {
		return err
	}
	if err = s.upsertMMRSnapshotTx(ctx, tx, matchID, mmrMode, playedAt, mmr, sourceLogPath); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ApplySnapshot(ctx context.Context, matchID int64, snapshot BattleSnapshot, local LocalAccount) error {
	localTeam := 0
	localKnown := false
	for _, player := range snapshot.Players {
		name := strings.TrimSpace(player.BaseInfo.RiskInfo.Name)
		userID := strings.TrimSpace(player.BaseInfo.UserID)
		if local.GameUserID != "" && userID == local.GameUserID {
			localTeam = player.BaseInfo.Team
			localKnown = true
			break
		}
		if local.DisplayName != "" && strings.EqualFold(name, local.DisplayName) {
			localTeam = player.BaseInfo.Team
			localKnown = true
			break
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	for _, player := range snapshot.Players {
		name := strings.TrimSpace(player.BaseInfo.RiskInfo.Name)
		userID := strings.TrimSpace(player.BaseInfo.UserID)
		isLocal := 0
		role := "unknown"
		if local.GameUserID != "" && userID == local.GameUserID {
			isLocal = 1
			role = "self"
		} else if local.DisplayName != "" && strings.EqualFold(name, local.DisplayName) {
			isLocal = 1
			role = "self"
		} else if localKnown {
			if player.BaseInfo.Team == localTeam {
				role = "teammate"
			} else {
				role = "opponent"
			}
		}

		if role != "unknown" {
			if _, err = tx.ExecContext(ctx, `
				DELETE FROM participants
				WHERE match_id = ? AND is_local = ? AND display_name = ? AND role = 'unknown'
				  AND (user_id = ? OR user_id = '')
			`, matchID, isLocal, name, userID); err != nil {
				return err
			}
		}

		if _, err = tx.ExecContext(ctx, `
			INSERT INTO participants (
				match_id, user_id, display_name, seat_index, team, role, is_local, source, raw_json, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, 'snapshot', '', ?, ?)
			ON CONFLICT(match_id, is_local, role, user_id, display_name) DO UPDATE SET
				seat_index = COALESCE(excluded.seat_index, participants.seat_index),
				team = COALESCE(excluded.team, participants.team),
				updated_at = excluded.updated_at
		`, matchID, userID, name, nullableInt(player.BaseInfo.Index), player.BaseInfo.Team, role, isLocal, nowUTC(), nowUTC()); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) IngestState(ctx context.Context, path string) (int64, error) {
	var offset int64
	err := s.db.QueryRowContext(ctx, `
		SELECT last_offset FROM ingest_state WHERE path = ?
	`, path).Scan(&offset)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return offset, err
}

func (s *Store) UpdateIngestState(ctx context.Context, path, kind string, offset, size, modTimeNS int64) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ingest_state (path, kind, last_offset, size, mod_time_ns, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			kind = excluded.kind,
			last_offset = excluded.last_offset,
			size = excluded.size,
			mod_time_ns = excluded.mod_time_ns,
			updated_at = excluded.updated_at
	`, path, kind, offset, size, modTimeNS, nowUTC())
	return err
}

func (s *Store) MatchIDByRecordKey(ctx context.Context, recordKey string) (int64, error) {
	var matchID int64
	err := s.db.QueryRowContext(ctx, `
		SELECT id FROM matches WHERE local_account_id = 1 AND record_key = ?
	`, recordKey).Scan(&matchID)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return matchID, err
}

func (s *Store) upsertParticipantTx(ctx context.Context, tx *sql.Tx, matchID int64, participant NormalizedParticipant) error {
	userID := strings.TrimSpace(participant.UserID)
	name := strings.TrimSpace(participant.Name)
	if name == "" {
		return nil
	}
	if participant.Role != "unknown" {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM participants
			WHERE match_id = ? AND is_local = ? AND display_name = ? AND role = 'unknown'
			  AND (user_id = ? OR user_id = '')
		`, matchID, boolToInt(participant.IsLocal), name, userID); err != nil {
			return err
		}
	}

	_, err := tx.ExecContext(ctx, `
		INSERT INTO participants (
			match_id, user_id, display_name, seat_index, team, role, is_local, source, raw_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'record', ?, ?, ?)
		ON CONFLICT(match_id, is_local, role, user_id, display_name) DO UPDATE SET
			seat_index = COALESCE(excluded.seat_index, participants.seat_index),
			team = COALESCE(excluded.team, participants.team),
			raw_json = CASE WHEN excluded.raw_json <> '' THEN excluded.raw_json ELSE participants.raw_json END,
			updated_at = excluded.updated_at
	`, matchID, userID, name, nullableInt(participant.SeatIndex), nullableInt(participant.Team), participant.Role,
		boolToInt(participant.IsLocal), participant.RawJSON, nowUTC(), nowUTC())
	return err
}

func (s *Store) upsertMMRSnapshotTx(ctx context.Context, tx *sql.Tx, matchID int64, mode string, playedAt int64, mmr int, sourceLogPath string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO mmr_snapshots (
			match_id, mode, played_at, mmr, source_log_path, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(match_id, mode) DO UPDATE SET
			played_at = excluded.played_at,
			mmr = excluded.mmr,
			source_log_path = CASE WHEN excluded.source_log_path <> '' THEN excluded.source_log_path ELSE mmr_snapshots.source_log_path END,
			updated_at = excluded.updated_at
	`, matchID, mode, playedAt, mmr, sourceLogPath, nowUTC(), nowUTC())
	return err
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func nullableInt[T ~int | ~int64](value *T) any {
	if value == nil {
		return nil
	}
	return int64(*value)
}

func (s *Store) OverlayOpponentCard(ctx context.Context, mode string, opponent LiveOpponent, recentLimit int) (OverlayOpponentCard, error) {
	card := OverlayOpponentCard{
		UserID: opponent.UserID,
		Name:   strings.TrimSpace(opponent.Name),
	}

	summaryQuery := `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN m.result = 'win' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN m.result = 'loss' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(COALESCE(m.elo_delta, 0)), 0),
			COALESCE(MAX(m.played_at), 0),
			COALESCE(MAX(NULLIF(p.display_name, '')), '')
		FROM matches m
		JOIN participants p ON p.match_id = m.id
		WHERE p.role = 'opponent' AND m.mode = ?
	`
	recentQuery := `
		SELECT
			m.played_at,
			m.result,
			COALESCE(m.elo_delta, 0),
			COALESCE(m.mmr_after, 0),
			m.map_id
		FROM matches m
		JOIN participants p ON p.match_id = m.id
		WHERE p.role = 'opponent' AND m.mode = ?
	`

	var (
		args       []any
		displaySQL string
	)
	args = append(args, mode)
	if strings.TrimSpace(opponent.UserID) != "" {
		displaySQL = ` AND p.user_id = ?`
		args = append(args, strings.TrimSpace(opponent.UserID))
	} else {
		displaySQL = ` AND p.user_id = '' AND LOWER(p.display_name) = LOWER(?)`
		args = append(args, strings.TrimSpace(opponent.Name))
	}

	var bestName string
	if err := s.db.QueryRowContext(ctx, summaryQuery+displaySQL, args...).Scan(
		&card.Matches,
		&card.Wins,
		&card.Losses,
		&card.TotalEloDelta,
		&card.LastSeenAt,
		&bestName,
	); err != nil {
		return OverlayOpponentCard{}, err
	}
	if bestName != "" {
		card.Name = bestName
	}

	if recentLimit <= 0 {
		return card, nil
	}

	rows, err := s.db.QueryContext(ctx, recentQuery+displaySQL+` ORDER BY m.played_at DESC, m.id DESC LIMIT ?`, append(args, recentLimit)...)
	if err != nil {
		return OverlayOpponentCard{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var match OverlayRecentMatch
		if err := rows.Scan(&match.PlayedAt, &match.Result, &match.EloDelta, &match.MMRAfter, &match.MapID); err != nil {
			return OverlayOpponentCard{}, err
		}
		card.Recent = append(card.Recent, match)
	}
	if err := rows.Err(); err != nil {
		return OverlayOpponentCard{}, err
	}

	return card, nil
}

func (s *Store) String() string {
	return fmt.Sprintf("Store(%p)", s)
}
