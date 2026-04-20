package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	platformSteamPattern = regexp.MustCompile(`PlatformSteam id : ([0-9]+) , name : (.+?), APPID`)
	replaySavePattern    = regexp.MustCompile(`save binary success : (.+)$`)
)

const mechabellumSteamAppID = "669330"

type Service struct {
	config          Config
	store           *Store
	logger          *FileLogger
	logDir          string
	protonLogDir    string
	replayDir       string
	replayIndex     map[string]ReplayMetadata
	battleSnapshots map[string]BattleSnapshot
	overlay         overlayManager
	liveOverlayOn   bool
	liveSnapActive  bool
	latestSnapshot  BattleSnapshot
	pending         pendingMatch
}

type pendingMatch struct {
	MatchID  int64
	MMRMode  string
	PlayedAt int64
}

func NewService(ctx context.Context, config Config) (*Service, error) {
	config = config.WithDefaults()

	logger, err := OpenLogger(config.LogPath)
	if err != nil {
		return nil, err
	}
	store, err := OpenStore(ctx, config.DBPath)
	if err != nil {
		_ = logger.Close()
		return nil, err
	}
	overlay, err := newOverlayManager(config, logger)
	if err != nil {
		_ = store.Close()
		_ = logger.Close()
		return nil, err
	}

	service := &Service{
		config:          config,
		store:           store,
		logger:          logger,
		logDir:          filepath.Join(config.InstallDir, "ProjectDatas", "Log"),
		protonLogDir:    protonPlayerLogDir(config.InstallDir),
		replayDir:       filepath.Join(config.InstallDir, "ProjectDatas", "Replay"),
		replayIndex:     make(map[string]ReplayMetadata),
		battleSnapshots: make(map[string]BattleSnapshot),
		overlay:         overlay,
	}
	service.logf("service initialized install_dir=%q db=%q overlay=%q log_file=%q proton_log_dir=%q", config.InstallDir, config.DBPath, config.OverlayMode, config.LogPath, service.protonLogDir)
	return service, nil
}

func (s *Service) Close() error {
	if s.overlay != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.overlay.Shutdown(ctx)
	}
	s.logf("service closing")
	storeErr := s.store.Close()
	logErr := s.logger.Close()
	if storeErr != nil {
		return storeErr
	}
	return logErr
}

func (s *Service) Store() *Store {
	return s.store
}

func (s *Service) Backfill(ctx context.Context) error {
	s.logf("backfill started")
	logs := make([]string, 0)
	for _, root := range s.logRoots() {
		rootLogs, err := listFiles(root, false, isLogFile)
		if err != nil {
			return err
		}
		logs = append(logs, rootLogs...)
	}
	logs = uniqueStrings(logs)
	for _, path := range logs {
		if err := s.ProcessLogFile(ctx, path); err != nil {
			return err
		}
	}

	replays, err := listFiles(s.replayDir, true, isReplayFile)
	if err != nil {
		return err
	}
	for _, path := range replays {
		if err := s.ProcessReplayFile(ctx, path); err != nil {
			return err
		}
	}

	s.logf("backfill completed logs=%d replays=%d", len(logs), len(replays))
	return nil
}

func (s *Service) ProcessLogFile(ctx context.Context, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() || !isLogFile(path) {
		return nil
	}

	offset, err := s.store.IngestState(ctx, path)
	if err != nil {
		return err
	}
	if offset > info.Size() {
		offset = 0
	}

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return err
	}

	blob, err := io.ReadAll(file)
	if err != nil {
		return err
	}

	lastNewline := bytes.LastIndexByte(blob, '\n')
	newOffset := offset
	if lastNewline >= 0 {
		chunk := string(blob[:lastNewline+1])
		s.logf("processing log file path=%q offset=%d bytes=%d", path, offset, len(chunk))
		for _, line := range strings.Split(chunk, "\n") {
			if err := s.processLogLine(ctx, path, strings.TrimSpace(line)); err != nil {
				return err
			}
		}
		newOffset = offset + int64(lastNewline+1)
	}

	return s.store.UpdateIngestState(ctx, path, "log", newOffset, info.Size(), info.ModTime().UnixNano())
}

func (s *Service) ProcessReplayFile(ctx context.Context, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() || !isReplayFile(path) {
		return nil
	}

	meta, err := ParseReplayFile(path)
	if err != nil {
		return err
	}
	if meta.BattleID != "" {
		s.logf("indexed replay battle_id=%q path=%q participants=%d", meta.BattleID, meta.Path, len(meta.Participants))
		s.replayIndex[meta.BattleID] = meta
		if err := s.store.AttachReplayByBattleID(ctx, meta.BattleID, meta.Path); err != nil {
			return err
		}
	}

	return s.store.UpdateIngestState(ctx, path, "replay", info.Size(), info.Size(), info.ModTime().UnixNano())
}

func (s *Service) processLogLine(ctx context.Context, path, line string) error {
	if line == "" {
		return nil
	}
	if err := s.handleLiveLogLine(line); err != nil {
		return err
	}

	if platformID, displayName, ok := parsePlatformSteamLine(line); ok {
		return s.store.UpdateLocalIdentity(ctx, platformID, displayName)
	}

	if replayPath, battleID, ok := parseReplaySaveLine(line); ok {
		return s.handleReplaySave(ctx, replayPath, battleID)
	}

	if !strings.HasPrefix(line, "[{") {
		return nil
	}

	var objects []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &objects); err != nil {
		return nil
	}

	for _, object := range objects {
		switch {
		case object["record"] != nil:
			var payload struct {
				Record MatchRecord `json:"record"`
			}
			if err := json.Unmarshal(mustMarshalSingle(object), &payload); err != nil {
				return err
			}
			if _, err := s.upsertRecord(ctx, path, payload.Record, line, true); err != nil {
				return err
			}
		case object["records"] != nil:
			var payload struct {
				Records []MatchRecord `json:"records"`
			}
			if err := json.Unmarshal(mustMarshalSingle(object), &payload); err != nil {
				return err
			}
			if err := s.handleRecordList(ctx, path, payload.Records, line); err != nil {
				return err
			}
		case object["member"] != nil:
			var payload struct {
				Member MemberSummary `json:"member"`
			}
			if err := json.Unmarshal(mustMarshalSingle(object), &payload); err != nil {
				return err
			}
			if err := s.handleMemberSummary(ctx, path, payload.Member, line); err != nil {
				return err
			}
		case object["members"] != nil:
			var payload struct {
				Members []MemberSummary `json:"members"`
			}
			if err := json.Unmarshal(mustMarshalSingle(object), &payload); err != nil {
				return err
			}
			for _, member := range payload.Members {
				if err := s.handleMemberSummary(ctx, path, member, line); err != nil {
					return err
				}
			}
		case object["snap"] != nil:
			var payload struct {
				Snap BattleSnapshot `json:"snap"`
			}
			if err := json.Unmarshal(mustMarshalSingle(object), &payload); err != nil {
				return err
			}
			if err := s.handleSnapshot(ctx, payload.Snap); err != nil {
				return err
			}
		case object["winner"] != nil:
			var payload struct {
				Winner int `json:"winner"`
			}
			if err := json.Unmarshal(mustMarshalSingle(object), &payload); err != nil {
				return err
			}
			if s.pending.MatchID != 0 {
				if err := s.store.UpdateMatchWinner(ctx, s.pending.MatchID, payload.Winner); err != nil {
					return err
				}
			}
		default:
			if hasScoreFields(object) {
				var update ScoreUpdate
				if err := json.Unmarshal(mustMarshalSingle(object), &update); err != nil {
					return err
				}
				if err := s.handleScoreUpdate(ctx, path, update); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func (s *Service) logf(format string, args ...any) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.Printf(format, args...)
}

func (s *Service) handleRecordList(ctx context.Context, path string, records []MatchRecord, rawLine string) error {
	for _, record := range records {
		if _, err := s.upsertRecord(ctx, path, record, rawLine, false); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) upsertRecord(ctx context.Context, path string, record MatchRecord, rawLine string, setPending bool) (int64, error) {
	local, err := s.store.LocalAccount(ctx)
	if err != nil {
		return 0, err
	}
	match := normalizeRecord(local, record, path, rawLine)
	if match.BattleID == "" && s.pending.MatchID != 0 && setPending {
		// nothing to do, pending metadata comes later in the log
	}
	matchID, err := s.store.UpsertMatch(ctx, match)
	if err != nil {
		return 0, err
	}

	if setPending {
		s.pending = pendingMatch{
			MatchID:  matchID,
			MMRMode:  match.MMRMode,
			PlayedAt: match.PlayedAtUnix,
		}
	}

	return matchID, nil
}

func (s *Service) handleMemberSummary(ctx context.Context, path string, member MemberSummary, rawLine string) error {
	local, err := s.store.LocalAccount(ctx)
	if err != nil {
		return err
	}
	if !memberMatchesLocal(member, local) {
		return nil
	}

	if err := s.store.UpdateLocalGameIdentity(ctx, member.UserID, member.RiskInfo.Name); err != nil {
		return err
	}
	if err := s.store.UpdateCurrentScores(ctx, ScoreUpdate{
		EloScore:      member.EloScore,
		EloScore2v2:   member.EloScore2v2,
		EloScoreChaos: member.EloScoreChaos,
	}); err != nil {
		return err
	}

	local, err = s.store.LocalAccount(ctx)
	if err != nil {
		return err
	}

	if member.FPOutline == nil || len(member.FPOutline.Records) == 0 {
		return nil
	}

	matchIDs := make(map[string]int64, len(member.FPOutline.Records))
	for _, record := range member.FPOutline.Records {
		matchID, err := s.upsertRecord(ctx, path, record, rawLine, false)
		if err != nil {
			return err
		}
		matchIDs[recordKey(local.DisplayName, record)] = matchID
	}

	return s.reconstructSnapshots(ctx, path, local, member, matchIDs)
}

func (s *Service) reconstructSnapshots(ctx context.Context, path string, local LocalAccount, member MemberSummary, matchIDs map[string]int64) error {
	if member.FPOutline == nil {
		return nil
	}

	records := append([]MatchRecord(nil), member.FPOutline.Records...)
	sort.SliceStable(records, func(i, j int) bool {
		return records[i].Time > records[j].Time
	})

	current := map[string]int{}
	hasCurrent := map[string]bool{}
	if member.EloScore != nil {
		current["duel"] = *member.EloScore
		hasCurrent["duel"] = true
	}
	if member.EloScore2v2 != nil {
		current["team"] = *member.EloScore2v2
		hasCurrent["team"] = true
	}
	if member.EloScoreChaos != nil {
		current["chaos"] = *member.EloScoreChaos
		hasCurrent["chaos"] = true
	}

	for _, record := range records {
		mmrMode := inferMMRMode(record)
		if mmrMode == "" || record.EloPoint == nil || !hasCurrent[mmrMode] {
			continue
		}
		key := recordKey(local.DisplayName, record)
		matchID := matchIDs[key]
		if matchID == 0 {
			continue
		}
		mmr := current[mmrMode]
		if err := s.store.UpdateMMRAfter(ctx, matchID, mmrMode, mmr, record.Time, path); err != nil {
			return err
		}
		current[mmrMode] = mmr - *record.EloPoint
	}

	return nil
}

func (s *Service) handleSnapshot(ctx context.Context, snapshot BattleSnapshot) error {
	if snapshot.Info.BattleID == "" {
		return nil
	}
	s.battleSnapshots[snapshot.Info.BattleID] = snapshot
	s.latestSnapshot = snapshot
	s.liveSnapActive = true

	local, err := s.store.LocalAccount(ctx)
	if err != nil {
		return err
	}
	for _, player := range snapshot.Players {
		name := strings.TrimSpace(player.BaseInfo.RiskInfo.Name)
		if local.DisplayName != "" && strings.EqualFold(name, local.DisplayName) {
			if err := s.store.UpdateLocalGameIdentity(ctx, player.BaseInfo.UserID, name); err != nil {
				return err
			}
			break
		}
	}
	return s.updateLiveOverlay(ctx, snapshot)
}

func (s *Service) handleScoreUpdate(ctx context.Context, path string, update ScoreUpdate) error {
	if err := s.store.UpdateCurrentScores(ctx, update); err != nil {
		return err
	}
	if s.pending.MatchID == 0 || s.pending.MMRMode == "" {
		return nil
	}

	var mmr *int
	switch s.pending.MMRMode {
	case "duel":
		mmr = update.EloScore
	case "team":
		mmr = update.EloScore2v2
	case "chaos":
		mmr = update.EloScoreChaos
	}
	if mmr == nil {
		return nil
	}

	return s.store.UpdateMMRAfter(ctx, s.pending.MatchID, s.pending.MMRMode, *mmr, s.pending.PlayedAt, path)
}

func (s *Service) handleReplaySave(ctx context.Context, replayPath, battleID string) error {
	if replayPath == "" {
		return nil
	}
	if battleID != "" {
		if meta, ok := s.replayIndex[battleID]; ok && meta.Path != "" {
			replayPath = meta.Path
		}
	}

	if s.pending.MatchID != 0 {
		if err := s.store.AttachReplay(ctx, s.pending.MatchID, battleID, replayPath); err != nil {
			return err
		}
		if battleID != "" {
			local, err := s.store.LocalAccount(ctx)
			if err != nil {
				return err
			}
			if snapshot, ok := s.battleSnapshots[battleID]; ok {
				if err := s.store.ApplySnapshot(ctx, s.pending.MatchID, snapshot, local); err != nil {
					return err
				}
			}
		}
		s.pending = pendingMatch{}
		return nil
	}

	if battleID != "" {
		return s.store.AttachReplayByBattleID(ctx, battleID, replayPath)
	}
	return nil
}

func memberMatchesLocal(member MemberSummary, local LocalAccount) bool {
	if local.GameUserID != "" && member.UserID == local.GameUserID {
		return true
	}
	if local.DisplayName != "" && strings.EqualFold(strings.TrimSpace(member.RiskInfo.Name), local.DisplayName) {
		return true
	}
	return false
}

func hasScoreFields(object map[string]json.RawMessage) bool {
	return object["eloScore"] != nil || object["eloScore2v2"] != nil || object["eloScoreChaos"] != nil
}

func parsePlatformSteamLine(line string) (platformID, displayName string, ok bool) {
	match := platformSteamPattern.FindStringSubmatch(line)
	if len(match) != 3 {
		return "", "", false
	}
	return strings.TrimSpace(match[1]), strings.TrimSpace(match[2]), true
}

func parseReplaySaveLine(line string) (replayPath, battleID string, ok bool) {
	match := replaySavePattern.FindStringSubmatch(line)
	if len(match) != 2 {
		return "", "", false
	}
	replayPath = normalizeReplayPath(match[1])
	battleID = battleIDPattern.FindString(replayPath)
	return replayPath, battleID, replayPath != ""
}

func normalizeReplayPath(raw string) string {
	path := strings.TrimSpace(raw)
	path = strings.ReplaceAll(path, `\`, `/`)
	if strings.HasPrefix(strings.ToUpper(path), "Z:/") {
		path = path[2:]
	}
	if len(path) >= 2 && path[1] == ':' {
		path = path[2:]
	}
	return filepath.Clean(path)
}

func protonPlayerLogDir(installDir string) string {
	if installDir == "" {
		return ""
	}
	steamappsDir := filepath.Dir(filepath.Dir(installDir))
	return filepath.Join(
		steamappsDir,
		"compatdata",
		mechabellumSteamAppID,
		"pfx",
		"drive_c",
		"users",
		"steamuser",
		"AppData",
		"LocalLow",
		"GameRiver",
		"Mechabellum",
	)
}

func (s *Service) logRoots() []string {
	return uniqueStrings([]string{s.logDir, s.protonLogDir})
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func listFiles(root string, recursive bool, keep func(string) bool) ([]string, error) {
	var files []string
	walk := func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && !recursive {
				return filepath.SkipDir
			}
			return nil
		}
		if keep(path) {
			files = append(files, path)
		}
		return nil
	}
	if err := filepath.WalkDir(root, walk); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func isLogFile(path string) bool {
	base := filepath.Base(path)
	lower := strings.ToLower(base)
	if lower == "player.log" || lower == "player-prev.log" {
		return true
	}
	return strings.HasSuffix(lower, ".txt") && strings.HasPrefix(base, "[Auto]")
}

func isReplayFile(path string) bool {
	return strings.HasSuffix(strings.ToLower(path), ".grbr")
}

func mustMarshalSingle(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("failed to marshal helper payload: %v", err))
	}
	return data
}
