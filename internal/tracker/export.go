package tracker

import (
	"context"
	"database/sql"
	"encoding/csv"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (s *Service) Export(ctx context.Context) error {
	if err := os.MkdirAll(s.config.ExportDir, 0o755); err != nil {
		return err
	}
	if err := s.exportMatchesCSV(ctx); err != nil {
		return err
	}
	if err := s.exportMMRHistoryCSV(ctx); err != nil {
		return err
	}
	return s.exportOpponentsCSV(ctx)
}

func (s *Service) exportMatchesCSV(ctx context.Context) error {
	file, err := os.Create(filepath.Join(s.config.ExportDir, "matches.csv"))
	if err != nil {
		return err
	}
	defer file.Close()

	writer := csv.NewWriter(file)
	defer writer.Flush()

	if err := writer.Write([]string{
		"played_at",
		"mode",
		"mmr_mode",
		"result",
		"points_delta",
		"elo_delta",
		"mmr_after",
		"map_id",
		"season",
		"is_fun",
		"participant_count",
		"opponents",
		"battle_id",
		"replay_path",
		"source_log_path",
	}); err != nil {
		return err
	}

	rows, err := s.store.DB().QueryContext(ctx, `
		SELECT id, played_at, mode, mmr_mode, result, points_delta, COALESCE(elo_delta, ''), COALESCE(mmr_after, ''),
		       map_id, season, is_fun, participant_count, battle_id, replay_path, source_log_path
		FROM matches
		ORDER BY played_at ASC, id ASC
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			matchID          int64
			playedAt         int64
			mode             string
			mmrMode          string
			result           string
			pointsDelta      int
			eloDelta         string
			mmrAfter         string
			mapID            int
			season           int
			isFun            int
			participantCount int
			battleID         string
			replayPath       string
			sourceLogPath    string
		)
		if err := rows.Scan(
			&matchID,
			&playedAt,
			&mode,
			&mmrMode,
			&result,
			&pointsDelta,
			&eloDelta,
			&mmrAfter,
			&mapID,
			&season,
			&isFun,
			&participantCount,
			&battleID,
			&replayPath,
			&sourceLogPath,
		); err != nil {
			return err
		}

		opponents, err := participantNames(ctx, s.store.DB(), matchID, true)
		if err != nil {
			return err
		}
		if len(opponents) == 0 {
			opponents, err = participantNames(ctx, s.store.DB(), matchID, false)
			if err != nil {
				return err
			}
		}

		if err := writer.Write([]string{
			time.Unix(playedAt, 0).UTC().Format(time.RFC3339),
			mode,
			mmrMode,
			result,
			strconv.Itoa(pointsDelta),
			eloDelta,
			mmrAfter,
			strconv.Itoa(mapID),
			strconv.Itoa(season),
			strconv.FormatBool(isFun == 1),
			strconv.Itoa(participantCount),
			strings.Join(opponents, "|"),
			battleID,
			replayPath,
			sourceLogPath,
		}); err != nil {
			return err
		}
	}

	return rows.Err()
}

func (s *Service) exportMMRHistoryCSV(ctx context.Context) error {
	file, err := os.Create(filepath.Join(s.config.ExportDir, "mmr_history.csv"))
	if err != nil {
		return err
	}
	defer file.Close()

	writer := csv.NewWriter(file)
	defer writer.Flush()

	if err := writer.Write([]string{"played_at", "mode", "mmr", "match_id"}); err != nil {
		return err
	}

	rows, err := s.store.DB().QueryContext(ctx, `
		SELECT played_at, mode, mmr, match_id
		FROM mmr_snapshots
		ORDER BY played_at ASC, id ASC
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var playedAt int64
		var mode string
		var mmr int
		var matchID int64
		if err := rows.Scan(&playedAt, &mode, &mmr, &matchID); err != nil {
			return err
		}
		if err := writer.Write([]string{
			time.Unix(playedAt, 0).UTC().Format(time.RFC3339),
			mode,
			strconv.Itoa(mmr),
			strconv.FormatInt(matchID, 10),
		}); err != nil {
			return err
		}
	}

	return rows.Err()
}

func (s *Service) exportOpponentsCSV(ctx context.Context) error {
	file, err := os.Create(filepath.Join(s.config.ExportDir, "opponents.csv"))
	if err != nil {
		return err
	}
	defer file.Close()

	writer := csv.NewWriter(file)
	defer writer.Flush()

	if err := writer.Write([]string{
		"opponent_id",
		"opponent_name",
		"matches",
		"wins",
		"losses",
		"win_rate",
		"total_elo_delta",
		"first_seen",
		"last_seen",
	}); err != nil {
		return err
	}

	rows, err := s.store.DB().QueryContext(ctx, `
		SELECT
			CASE WHEN p.user_id <> '' THEN p.user_id ELSE p.display_name END AS opponent_key,
			MAX(p.display_name) AS opponent_name,
			COUNT(*) AS matches,
			SUM(CASE WHEN m.result = 'win' THEN 1 ELSE 0 END) AS wins,
			SUM(CASE WHEN m.result = 'loss' THEN 1 ELSE 0 END) AS losses,
			COALESCE(SUM(m.elo_delta), 0) AS total_elo_delta,
			MIN(m.played_at) AS first_seen,
			MAX(m.played_at) AS last_seen
		FROM participants p
		JOIN matches m ON m.id = p.match_id
		WHERE p.role = 'opponent'
		GROUP BY opponent_key
		ORDER BY matches DESC, opponent_name ASC
	`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			opponentID    string
			opponentName  string
			matches       int
			wins          int
			losses        int
			totalEloDelta int
			firstSeen     int64
			lastSeen      int64
		)
		if err := rows.Scan(&opponentID, &opponentName, &matches, &wins, &losses, &totalEloDelta, &firstSeen, &lastSeen); err != nil {
			return err
		}
		winRate := 0.0
		if matches > 0 {
			winRate = float64(wins) / float64(matches)
		}
		if err := writer.Write([]string{
			opponentID,
			opponentName,
			strconv.Itoa(matches),
			strconv.Itoa(wins),
			strconv.Itoa(losses),
			strconv.FormatFloat(winRate, 'f', 4, 64),
			strconv.Itoa(totalEloDelta),
			time.Unix(firstSeen, 0).UTC().Format(time.RFC3339),
			time.Unix(lastSeen, 0).UTC().Format(time.RFC3339),
		}); err != nil {
			return err
		}
	}

	return rows.Err()
}

func participantNames(ctx context.Context, db *sql.DB, matchID int64, opponentsOnly bool) ([]string, error) {
	query := `SELECT display_name FROM participants WHERE match_id = ? AND is_local = 0`
	if opponentsOnly {
		query += ` AND role = 'opponent'`
	}
	query += ` ORDER BY display_name ASC`

	rows, err := db.QueryContext(ctx, query, matchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
