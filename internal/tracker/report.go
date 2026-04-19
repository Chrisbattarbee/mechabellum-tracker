package tracker

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

func (s *Service) SummaryReport(ctx context.Context, mode string) (string, error) {
	var args []any
	where := ""
	if mode != "" {
		where = "WHERE mode = ?"
		args = append(args, mode)
	}

	var total, wins, losses int
	if err := s.store.DB().QueryRowContext(ctx, fmt.Sprintf(`
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN result = 'win' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN result = 'loss' THEN 1 ELSE 0 END), 0)
		FROM matches
		%s
	`, where), args...).Scan(&total, &wins, &losses); err != nil {
		return "", err
	}

	local, err := s.store.LocalAccount(ctx)
	if err != nil {
		return "", err
	}

	lines := []string{
		fmt.Sprintf("Matches: %d", total),
		fmt.Sprintf("Wins: %d", wins),
		fmt.Sprintf("Losses: %d", losses),
	}
	if local.CurrentEloDuel != nil {
		lines = append(lines, fmt.Sprintf("Current duel MMR: %d", *local.CurrentEloDuel))
	}
	if local.CurrentEloTeam != nil {
		lines = append(lines, fmt.Sprintf("Current team MMR: %d", *local.CurrentEloTeam))
	}
	if local.CurrentEloChaos != nil {
		lines = append(lines, fmt.Sprintf("Current chaos MMR: %d", *local.CurrentEloChaos))
	}

	rows, err := s.store.DB().QueryContext(ctx, fmt.Sprintf(`
		SELECT id, played_at, mode, result, COALESCE(elo_delta, 0), COALESCE(mmr_after, 0)
		FROM matches
		%s
		ORDER BY played_at DESC, id DESC
		LIMIT 5
	`, where), args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	lines = append(lines, "", "Recent matches:")
	for rows.Next() {
		var (
			matchID  int64
			playedAt int64
			rowMode  string
			result   string
			eloDelta int
			mmrAfter int
		)
		if err := rows.Scan(&matchID, &playedAt, &rowMode, &result, &eloDelta, &mmrAfter); err != nil {
			return "", err
		}
		opponents, err := participantNames(ctx, s.store.DB(), matchID, true)
		if err != nil {
			return "", err
		}
		if len(opponents) == 0 {
			opponents, err = participantNames(ctx, s.store.DB(), matchID, false)
			if err != nil {
				return "", err
			}
		}
		lines = append(lines, fmt.Sprintf(
			"- %s | %s | %s | elo %+d | mmr %d | %s",
			time.Unix(playedAt, 0).UTC().Format(time.RFC3339),
			rowMode,
			result,
			eloDelta,
			mmrAfter,
			strings.Join(opponents, ", "),
		))
	}

	return strings.Join(lines, "\n"), rows.Err()
}

func (s *Service) OpponentReport(ctx context.Context, nameOrID, mode string) (string, error) {
	var (
		args    []any
		modeSQL string
	)
	args = append(args, nameOrID, nameOrID)
	if mode != "" {
		modeSQL = "AND m.mode = ?"
		args = append(args, mode)
	}

	rows, err := s.store.DB().QueryContext(ctx, fmt.Sprintf(`
		SELECT m.played_at, m.mode, m.result, COALESCE(m.elo_delta, 0), COALESCE(m.mmr_after, 0), p.display_name, p.user_id
		FROM matches m
		JOIN participants p ON p.match_id = m.id
		WHERE p.role = 'opponent' AND (LOWER(p.display_name) = LOWER(?) OR p.user_id = ?)
		%s
		ORDER BY m.played_at DESC, m.id DESC
	`, modeSQL), args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	type row struct {
		playedAt int64
		mode     string
		result   string
		eloDelta int
		mmrAfter int
		name     string
		userID   string
	}

	var matched []row
	for rows.Next() {
		var current row
		if err := rows.Scan(&current.playedAt, &current.mode, &current.result, &current.eloDelta, &current.mmrAfter, &current.name, &current.userID); err != nil {
			return "", err
		}
		matched = append(matched, current)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(matched) == 0 {
		return "", sql.ErrNoRows
	}

	wins := 0
	losses := 0
	totalElo := 0
	for _, match := range matched {
		if match.result == "win" {
			wins++
		}
		if match.result == "loss" {
			losses++
		}
		totalElo += match.eloDelta
	}

	lines := []string{
		fmt.Sprintf("Opponent: %s", matched[0].name),
		fmt.Sprintf("Matches: %d", len(matched)),
		fmt.Sprintf("Wins: %d", wins),
		fmt.Sprintf("Losses: %d", losses),
		fmt.Sprintf("Total elo delta: %+d", totalElo),
		"",
		"Recent matches:",
	}
	for _, match := range matched {
		lines = append(lines, fmt.Sprintf(
			"- %s | %s | %s | elo %+d | mmr %d",
			time.Unix(match.playedAt, 0).UTC().Format(time.RFC3339),
			match.mode,
			match.result,
			match.eloDelta,
			match.mmrAfter,
		))
	}

	return strings.Join(lines, "\n"), nil
}
