package tracker

import (
	"context"
	"sort"
	"strings"
	"time"
)

func (s *Service) handleLiveLogLine(line string) error {
	switch {
	case strings.Contains(line, "match enter deploy state"),
		strings.Contains(line, "player quit match"),
		strings.Contains(line, "clear match data"):
		s.liveSnapActive = false
		if !s.liveOverlayOn || s.overlay == nil {
			return nil
		}
		s.logf("clearing overlay due to live log line=%q", line)
		return s.overlay.Clear()
	default:
		return nil
	}
}

func (s *Service) updateLiveOverlay(ctx context.Context, snapshot BattleSnapshot) error {
	if !s.liveOverlayOn || s.overlay == nil {
		return nil
	}

	local, err := s.store.LocalAccount(ctx)
	if err != nil {
		return err
	}

	liveMatch, ok := buildLiveMatchState(snapshot, local)
	if !ok {
		s.logf("snapshot ignored for overlay battle_id=%q players=%d local_found=false", snapshot.Info.BattleID, len(snapshot.Players))
		return nil
	}
	s.logf("live overlay snapshot battle_id=%q mode=%q opponents=%d", liveMatch.BattleID, liveMatch.Mode, len(liveMatch.Opponents))

	state, err := s.overlayStateForLiveMatch(ctx, liveMatch)
	if err != nil {
		return err
	}
	s.logf("overlay state built battle_id=%q visible=%t cards=%d", state.BattleID, state.Visible, len(state.Opponents))

	return s.overlay.SetState(state)
}

func (s *Service) resumeLiveOverlay(ctx context.Context) error {
	if !s.liveOverlayOn || s.overlay == nil {
		return nil
	}
	if !s.liveSnapActive || s.latestSnapshot.Info.BattleID == "" {
		s.logf("live overlay resume skipped active=%t battle_id=%q", s.liveSnapActive, s.latestSnapshot.Info.BattleID)
		return nil
	}
	s.logf("resuming live overlay battle_id=%q", s.latestSnapshot.Info.BattleID)
	return s.updateLiveOverlay(ctx, s.latestSnapshot)
}

func buildLiveMatchState(snapshot BattleSnapshot, local LocalAccount) (LiveMatchState, bool) {
	if snapshot.Info.BattleID == "" || len(snapshot.Players) == 0 {
		return LiveMatchState{}, false
	}

	mode := "team"
	if len(snapshot.Players) <= 2 {
		mode = "duel"
	}

	localTeam := 0
	localFound := false
	for _, player := range snapshot.Players {
		if snapshotPlayerMatchesLocal(player, local) {
			localTeam = player.BaseInfo.Team
			localFound = true
			break
		}
	}
	if !localFound {
		return LiveMatchState{}, false
	}

	seen := make(map[string]struct{}, len(snapshot.Players))
	opponents := make([]LiveOpponent, 0, len(snapshot.Players)-1)
	for _, player := range snapshot.Players {
		if snapshotPlayerMatchesLocal(player, local) {
			continue
		}
		if mode == "team" && player.BaseInfo.Team == localTeam {
			continue
		}

		userID := strings.TrimSpace(player.BaseInfo.UserID)
		name := strings.TrimSpace(player.BaseInfo.RiskInfo.Name)
		if userID == "" && name == "" {
			continue
		}

		key := userID
		if key == "" {
			key = "name:" + strings.ToLower(name)
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}

		opponents = append(opponents, LiveOpponent{
			UserID: userID,
			Name:   name,
			Team:   player.BaseInfo.Team,
		})
	}
	if len(opponents) == 0 {
		return LiveMatchState{}, false
	}

	return LiveMatchState{
		BattleID:    snapshot.Info.BattleID,
		Mode:        mode,
		MapID:       snapshot.Info.MapID,
		Opponents:   opponents,
		GeneratedAt: time.Now().Unix(),
	}, true
}

func (s *Service) overlayStateForLiveMatch(ctx context.Context, liveMatch LiveMatchState) (OverlayState, error) {
	cards := make([]OverlayOpponentCard, 0, len(liveMatch.Opponents))
	for _, opponent := range liveMatch.Opponents {
		card, err := s.store.OverlayOpponentCard(ctx, liveMatch.Mode, opponent, overlayRecentLimit)
		if err != nil {
			return OverlayState{}, err
		}
		cards = append(cards, card)
	}

	sort.Slice(cards, func(i, j int) bool {
		if cards[i].Matches != cards[j].Matches {
			return cards[i].Matches > cards[j].Matches
		}
		return strings.ToLower(cards[i].Name) < strings.ToLower(cards[j].Name)
	})

	return OverlayState{
		Visible:     true,
		Mode:        liveMatch.Mode,
		BattleID:    liveMatch.BattleID,
		GeneratedAt: liveMatch.GeneratedAt,
		Opponents:   cards,
	}, nil
}

func snapshotPlayerMatchesLocal(player SnapshotPlayer, local LocalAccount) bool {
	userID := strings.TrimSpace(player.BaseInfo.UserID)
	name := strings.TrimSpace(player.BaseInfo.RiskInfo.Name)
	if local.GameUserID != "" && userID == strings.TrimSpace(local.GameUserID) {
		return true
	}
	if local.DisplayName != "" && strings.EqualFold(name, strings.TrimSpace(local.DisplayName)) {
		return true
	}
	return false
}
