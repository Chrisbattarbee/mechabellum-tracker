package tracker

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackfillDuelMatchAndExport(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fixture := newFixture(t)

	record := MatchRecord{
		Point:    100,
		Time:     1710000000,
		EloPoint: intPtr(14),
		MapID:    1011,
		Season:   7,
		Lobby: &LobbyRecord{
			Players: []PlayerRef{
				{
					UserID:   "opp-1",
					RiskInfo: RiskInfo{Name: "PenguinMage"},
					Index:    intPtr(1),
				},
			},
			Win:   1,
			Index: intPtr(2),
		},
	}

	replayPath := filepath.Join(fixture.replayDir, "2013_20260416--201418819_[CBatts]VS[PenguinMage].grbr")
	writeReplayFixture(t, replayPath, "20260416--201418819", []ReplayParticipant{
		{UserID: "local-1", Name: "CBatts"},
		{UserID: "opp-1", Name: "PenguinMage"},
	})

	logLines := []string{
		`[C] [] PlatformSteam id : 76561198066742136 , name : CBatts, APPID : 669330`,
		jsonArrayLine(map[string]any{"records": []MatchRecord{record}}),
		jsonArrayLine(map[string]any{"record": record}),
		jsonArrayLine(map[string]any{"member": MemberSummary{
			UserID:    "local-1",
			RiskInfo:  RiskInfo{Name: "CBatts"},
			EloScore:  intPtr(1450),
			FPOutline: &FPOutline{Records: []MatchRecord{record}},
		}}),
		"[C] save binary success : " + toWinePath(replayPath),
	}

	writeTextFile(t, filepath.Join(fixture.logDir, "[Auto]001.txt"), strings.Join(logLines, "\n")+"\n")

	service := fixture.service(ctx)
	defer service.Close()

	if err := service.Backfill(ctx); err != nil {
		t.Fatalf("backfill failed: %v", err)
	}
	if err := service.Export(ctx); err != nil {
		t.Fatalf("export failed: %v", err)
	}

	var (
		count        int
		mode         string
		result       string
		eloDelta     int
		mmrAfter     sql.NullInt64
		replayStored string
	)
	if err := service.Store().DB().QueryRowContext(ctx, `
		SELECT COUNT(*), MIN(mode), MIN(result), MIN(COALESCE(elo_delta, 0)), MIN(mmr_after), MIN(replay_path)
		FROM matches
	`).Scan(&count, &mode, &result, &eloDelta, &mmrAfter, &replayStored); err != nil {
		t.Fatalf("query failed: %v", err)
	}

	if count != 1 {
		t.Fatalf("expected 1 match, got %d", count)
	}
	if mode != "duel" {
		t.Fatalf("expected duel mode, got %q", mode)
	}
	if result != "win" {
		t.Fatalf("expected win result, got %q", result)
	}
	if eloDelta != 14 {
		t.Fatalf("expected elo delta 14, got %d", eloDelta)
	}
	if !mmrAfter.Valid || mmrAfter.Int64 != 1450 {
		t.Fatalf("expected mmr_after 1450, got %+v", mmrAfter)
	}
	if replayStored != replayPath {
		t.Fatalf("expected replay path %q, got %q", replayPath, replayStored)
	}

	matchesCSV := readFile(t, filepath.Join(fixture.exportDir, "matches.csv"))
	if !strings.Contains(matchesCSV, "PenguinMage") {
		t.Fatalf("matches export missing opponent name: %s", matchesCSV)
	}
}

func TestTeamMatchUsesSnapshotRoles(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fixture := newFixture(t)

	record := MatchRecord{
		Point:    600,
		Time:     1710000100,
		EloPoint: intPtr(19),
		MapID:    2021,
		Season:   7,
		Lobby: &LobbyRecord{
			Players: []PlayerRef{
				{UserID: "teammate-1", RiskInfo: RiskInfo{Name: "Teammate"}, Index: intPtr(2)},
				{UserID: "opp-1", RiskInfo: RiskInfo{Name: "OpponentOne"}, Index: intPtr(3)},
				{UserID: "opp-2", RiskInfo: RiskInfo{Name: "OpponentTwo"}, Index: intPtr(4)},
			},
			Win:   1,
			Index: intPtr(1),
		},
	}

	replayPath := filepath.Join(fixture.replayDir, "2011_20260405--268464525_[CBatts]VS[johnnykottak].grbr")
	writeReplayFixture(t, replayPath, "20260405--268464525", []ReplayParticipant{
		{UserID: "local-1", Name: "CBatts"},
		{UserID: "teammate-1", Name: "Teammate"},
		{UserID: "opp-1", Name: "OpponentOne"},
		{UserID: "opp-2", Name: "OpponentTwo"},
	})

	snapshot := map[string]any{
		"snap": map[string]any{
			"players": []map[string]any{
				{"baseInfo": map[string]any{"userid": "local-1", "team": 1, "riskInfo": map[string]any{"name": "CBatts"}}},
				{"baseInfo": map[string]any{"userid": "teammate-1", "team": 1, "riskInfo": map[string]any{"name": "Teammate"}}},
				{"baseInfo": map[string]any{"userid": "opp-1", "team": 2, "riskInfo": map[string]any{"name": "OpponentOne"}}},
				{"baseInfo": map[string]any{"userid": "opp-2", "team": 2, "riskInfo": map[string]any{"name": "OpponentTwo"}}},
			},
			"info": map[string]any{"BattleID": "20260405--268464525", "MapID": 2021, "Type": 3, "SubType": 1},
		},
	}

	logLines := []string{
		`[C] [] PlatformSteam id : 76561198066742136 , name : CBatts, APPID : 669330`,
		jsonArrayLine(snapshot),
		jsonArrayLine(map[string]any{"record": record}),
		jsonArrayLine(map[string]any{"member": MemberSummary{
			UserID:      "local-1",
			RiskInfo:    RiskInfo{Name: "CBatts"},
			EloScore2v2: intPtr(1424),
			FPOutline:   &FPOutline{Records: []MatchRecord{record}},
		}}),
		"[C] save binary success : " + toWinePath(replayPath),
	}
	writeTextFile(t, filepath.Join(fixture.logDir, "[Auto]002.txt"), strings.Join(logLines, "\n")+"\n")

	service := fixture.service(ctx)
	defer service.Close()

	if err := service.Backfill(ctx); err != nil {
		t.Fatalf("backfill failed: %v", err)
	}
	if err := service.Export(ctx); err != nil {
		t.Fatalf("export failed: %v", err)
	}

	var mode string
	if err := service.Store().DB().QueryRowContext(ctx, `SELECT mode FROM matches LIMIT 1`).Scan(&mode); err != nil {
		t.Fatalf("mode query failed: %v", err)
	}
	if mode != "team" {
		t.Fatalf("expected team mode, got %q", mode)
	}

	var opponentCount, teammateCount int
	if err := service.Store().DB().QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN role = 'opponent' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN role = 'teammate' THEN 1 ELSE 0 END), 0)
		FROM participants
		WHERE is_local = 0
	`).Scan(&opponentCount, &teammateCount); err != nil {
		t.Fatalf("role query failed: %v", err)
	}
	if opponentCount != 2 || teammateCount != 1 {
		t.Fatalf("expected 2 opponents and 1 teammate, got opponents=%d teammate=%d", opponentCount, teammateCount)
	}

	opponentsCSV := readFile(t, filepath.Join(fixture.exportDir, "opponents.csv"))
	if !strings.Contains(opponentsCSV, "OpponentOne") || !strings.Contains(opponentsCSV, "OpponentTwo") {
		t.Fatalf("opponents export missing expected opponents: %s", opponentsCSV)
	}
	if strings.Contains(opponentsCSV, "Teammate") {
		t.Fatalf("opponents export should not include teammate: %s", opponentsCSV)
	}
}

func TestEventRecordMode(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fixture := newFixture(t)

	record := MatchRecord{
		Point:    500,
		Time:     1710000200,
		EloPoint: intPtr(9),
		MapID:    1012,
		Season:   7,
		Match: &EventRecord{
			ID:    260404103,
			Round: 5,
			Players: []PlayerRef{
				{UserID: "event-opp", RiskInfo: RiskInfo{Name: "TournamentPlayer"}, Index: intPtr(1)},
			},
			Win: 1,
		},
	}

	logLines := []string{
		`[C] [] PlatformSteam id : 76561198066742136 , name : CBatts, APPID : 669330`,
		jsonArrayLine(map[string]any{"record": record}),
	}
	writeTextFile(t, filepath.Join(fixture.logDir, "[Auto]003.txt"), strings.Join(logLines, "\n")+"\n")

	service := fixture.service(ctx)
	defer service.Close()

	if err := service.Backfill(ctx); err != nil {
		t.Fatalf("backfill failed: %v", err)
	}

	var (
		mode      string
		snapshots int
	)
	if err := service.Store().DB().QueryRowContext(ctx, `SELECT mode FROM matches LIMIT 1`).Scan(&mode); err != nil {
		t.Fatalf("mode query failed: %v", err)
	}
	if err := service.Store().DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM mmr_snapshots`).Scan(&snapshots); err != nil {
		t.Fatalf("snapshot query failed: %v", err)
	}
	if mode != "event" {
		t.Fatalf("expected event mode, got %q", mode)
	}
	if snapshots != 0 {
		t.Fatalf("expected no mmr snapshots for event records, got %d", snapshots)
	}
}

func TestDedupedHistoryAndIncrementalLogIngest(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fixture := newFixture(t)

	recordA := MatchRecord{
		Point:    100,
		Time:     1710000300,
		EloPoint: intPtr(12),
		MapID:    1032,
		Season:   7,
		Lobby: &LobbyRecord{
			Players: []PlayerRef{{UserID: "opp-1", RiskInfo: RiskInfo{Name: "SameOpponent"}}},
			Win:     1,
		},
	}
	recordB := MatchRecord{
		Point:    92,
		Time:     1710000400,
		EloPoint: intPtr(-7),
		MapID:    1031,
		Season:   7,
		Lobby: &LobbyRecord{
			Players: []PlayerRef{{UserID: "opp-2", RiskInfo: RiskInfo{Name: "NewOpponent"}}},
			Win:     -1,
		},
	}

	log1 := filepath.Join(fixture.logDir, "[Auto]010.txt")
	log2 := filepath.Join(fixture.logDir, "[Auto]011.txt")
	lines := []string{
		`[C] [] PlatformSteam id : 76561198066742136 , name : CBatts, APPID : 669330`,
		jsonArrayLine(map[string]any{"records": []MatchRecord{recordA}}),
	}
	writeTextFile(t, log1, strings.Join(lines, "\n")+"\n")
	writeTextFile(t, log2, strings.Join(lines, "\n")+"\n")

	service := fixture.service(ctx)
	defer service.Close()

	if err := service.Backfill(ctx); err != nil {
		t.Fatalf("backfill failed: %v", err)
	}

	if count := countMatches(t, ctx, service.Store().DB()); count != 1 {
		t.Fatalf("expected 1 deduped match, got %d", count)
	}

	appendTextFile(t, log2, jsonArrayLine(map[string]any{"record": recordB})+"\n")
	if err := service.ProcessLogFile(ctx, log2); err != nil {
		t.Fatalf("incremental process failed: %v", err)
	}

	if count := countMatches(t, ctx, service.Store().DB()); count != 2 {
		t.Fatalf("expected 2 matches after append, got %d", count)
	}
}

func TestIsLogFileRecognizesProtonPlayerLogs(t *testing.T) {
	t.Parallel()

	if !isLogFile("/tmp/Player.log") {
		t.Fatal("expected Player.log to be recognized as a log file")
	}
	if !isLogFile("/tmp/Player-prev.log") {
		t.Fatal("expected Player-prev.log to be recognized as a log file")
	}
	if !isLogFile("/tmp/[Auto]123.txt") {
		t.Fatal("expected [Auto] log to be recognized as a log file")
	}
	if isLogFile("/tmp/random.txt") {
		t.Fatal("did not expect unrelated txt file to be recognized as a log file")
	}
}

func TestProtonPlayerLogDir(t *testing.T) {
	t.Parallel()

	installDir := "/home/chris/.local/share/Steam/steamapps/common/Mechabellum"
	want := "/home/chris/.local/share/Steam/steamapps/compatdata/669330/pfx/drive_c/users/steamuser/AppData/LocalLow/GameRiver/Mechabellum"
	if got := protonPlayerLogDir(installDir); got != want {
		t.Fatalf("unexpected proton log dir %q", got)
	}
}

type fixturePaths struct {
	root       string
	installDir string
	logDir     string
	replayDir  string
	exportDir  string
	dbPath     string
}

func newFixture(t *testing.T) fixturePaths {
	t.Helper()

	root := t.TempDir()
	installDir := filepath.Join(root, "install")
	logDir := filepath.Join(installDir, "ProjectDatas", "Log")
	replayDir := filepath.Join(installDir, "ProjectDatas", "Replay")
	exportDir := filepath.Join(root, "exports")
	dbPath := filepath.Join(root, "tracker.db")

	for _, dir := range []string{logDir, replayDir, exportDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir failed: %v", err)
		}
	}

	return fixturePaths{
		root:       root,
		installDir: installDir,
		logDir:     logDir,
		replayDir:  replayDir,
		exportDir:  exportDir,
		dbPath:     dbPath,
	}
}

func (f fixturePaths) service(ctx context.Context) *Service {
	service, err := NewService(ctx, Config{
		InstallDir: f.installDir,
		DBPath:     f.dbPath,
		ExportDir:  f.exportDir,
	})
	if err != nil {
		panic(err)
	}
	return service
}

func jsonArrayLine(value any) string {
	data, err := json.Marshal([]any{value})
	if err != nil {
		panic(err)
	}
	return string(data)
}

func writeReplayFixture(t *testing.T, path, battleID string, players []ReplayParticipant) {
	t.Helper()

	var builder strings.Builder
	builder.WriteString("\x00\x01binary")
	builder.WriteString(battleID)
	builder.WriteString(`<?xml version="1.0" encoding="utf-8"?>`)
	builder.WriteString(`<BattleRecord><playerRecords>`)
	for _, player := range players {
		builder.WriteString(`<PlayerRecord>`)
		builder.WriteString(`<id>` + player.UserID + `</id>`)
		builder.WriteString(`<name>` + player.Name + `</name>`)
		builder.WriteString(`</PlayerRecord>`)
	}
	builder.WriteString(`</playerRecords></BattleRecord>`)
	writeTextFile(t, path, builder.String())
}

func writeTextFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write file failed: %v", err)
	}
}

func appendTextFile(t *testing.T, path, contents string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open append failed: %v", err)
	}
	defer file.Close()
	if _, err := file.WriteString(contents); err != nil {
		t.Fatalf("append failed: %v", err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file failed: %v", err)
	}
	return string(data)
}

func toWinePath(path string) string {
	return "Z:" + strings.ReplaceAll(path, "/", `\`)
}

func countMatches(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM matches`).Scan(&count); err != nil {
		t.Fatalf("count query failed: %v", err)
	}
	return count
}

func intPtr(value int) *int {
	return &value
}
