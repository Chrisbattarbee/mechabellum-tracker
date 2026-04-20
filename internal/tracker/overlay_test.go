package tracker

import (
	"context"
	"testing"
)

func TestHandleSnapshotUpdatesLiveOverlay(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fixture := newFixture(t)
	service := fixture.service(ctx)
	defer service.Close()

	fake := &fakeOverlay{}
	service.overlay = fake
	service.liveOverlayOn = true

	if err := service.Store().UpdateLocalIdentity(ctx, "76561198066742136", "CBatts"); err != nil {
		t.Fatalf("update local identity failed: %v", err)
	}
	if err := service.Store().UpdateLocalGameIdentity(ctx, "local-1", "CBatts"); err != nil {
		t.Fatalf("update local game identity failed: %v", err)
	}

	seedOverlayMatch(t, ctx, service.Store(), NormalizedMatch{
		RecordKey:        "team-1",
		PlayedAtUnix:     1710001000,
		Mode:             "team",
		RawMode:          "team_record",
		MMRMode:          "team",
		Result:           "win",
		EloDelta:         intPtr(18),
		MMRAfter:         intPtr(1424),
		MapID:            2021,
		Season:           7,
		ParticipantCount: 4,
		SourceLogPath:    "seed",
		Participants: []NormalizedParticipant{
			{UserID: "local-1", Name: "CBatts", Role: "self", IsLocal: true, Team: intPtr(1)},
			{UserID: "mate-1", Name: "Teammate", Role: "teammate", Team: intPtr(1)},
			{UserID: "opp-1", Name: "OpponentOne", Role: "opponent", Team: intPtr(2)},
			{UserID: "opp-2", Name: "OpponentTwo", Role: "opponent", Team: intPtr(2)},
		},
	})
	seedOverlayMatch(t, ctx, service.Store(), NormalizedMatch{
		RecordKey:        "team-2",
		PlayedAtUnix:     1710002000,
		Mode:             "team",
		RawMode:          "team_record",
		MMRMode:          "team",
		Result:           "loss",
		EloDelta:         intPtr(-12),
		MMRAfter:         intPtr(1412),
		MapID:            2012,
		Season:           7,
		ParticipantCount: 4,
		SourceLogPath:    "seed",
		Participants: []NormalizedParticipant{
			{UserID: "local-1", Name: "CBatts", Role: "self", IsLocal: true, Team: intPtr(1)},
			{UserID: "mate-2", Name: "AnotherMate", Role: "teammate", Team: intPtr(1)},
			{UserID: "opp-1", Name: "OpponentOne", Role: "opponent", Team: intPtr(2)},
			{UserID: "opp-3", Name: "OpponentThree", Role: "opponent", Team: intPtr(2)},
		},
	})
	seedOverlayMatch(t, ctx, service.Store(), NormalizedMatch{
		RecordKey:        "duel-1",
		PlayedAtUnix:     1710003000,
		Mode:             "duel",
		RawMode:          "duel_record",
		MMRMode:          "duel",
		Result:           "win",
		EloDelta:         intPtr(9),
		MMRAfter:         intPtr(1501),
		MapID:            1031,
		Season:           7,
		ParticipantCount: 2,
		SourceLogPath:    "seed",
		Participants: []NormalizedParticipant{
			{UserID: "local-1", Name: "CBatts", Role: "self", IsLocal: true, Team: intPtr(1)},
			{UserID: "opp-1", Name: "OpponentOne", Role: "opponent", Team: intPtr(2)},
		},
	})

	snapshot := BattleSnapshot{
		Players: []SnapshotPlayer{
			newSnapshotPlayer("local-1", "CBatts", 1),
			newSnapshotPlayer("mate-9", "CurrentMate", 1),
			newSnapshotPlayer("opp-1", "OpponentOne", 2),
			newSnapshotPlayer("opp-2", "OpponentTwo", 2),
		},
	}
	snapshot.Info.BattleID = "20260419--overlay-001"
	snapshot.Info.MapID = 2021

	if err := service.handleSnapshot(ctx, snapshot); err != nil {
		t.Fatalf("handle snapshot failed: %v", err)
	}

	if fake.setCalls != 1 {
		t.Fatalf("expected 1 overlay update, got %d", fake.setCalls)
	}
	if fake.lastState.Mode != "team" {
		t.Fatalf("expected team overlay mode, got %q", fake.lastState.Mode)
	}
	if len(fake.lastState.Opponents) != 2 {
		t.Fatalf("expected 2 opponent cards, got %d", len(fake.lastState.Opponents))
	}
	if fake.lastState.Opponents[0].Name != "OpponentOne" {
		t.Fatalf("expected opponent one first by match count, got %+v", fake.lastState.Opponents)
	}
	if fake.lastState.Opponents[0].Matches != 2 || fake.lastState.Opponents[0].Wins != 1 || fake.lastState.Opponents[0].Losses != 1 {
		t.Fatalf("unexpected opponent one summary: %+v", fake.lastState.Opponents[0])
	}
	if len(fake.lastState.Opponents[0].Recent) != 2 {
		t.Fatalf("expected 2 same-mode recent matches for opponent one, got %+v", fake.lastState.Opponents[0].Recent)
	}
	if fake.lastState.Opponents[1].Name != "OpponentTwo" || fake.lastState.Opponents[1].Matches != 1 {
		t.Fatalf("unexpected opponent two summary: %+v", fake.lastState.Opponents[1])
	}
}

func TestHandleSnapshotSkipsOverlayDuringBackfill(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fixture := newFixture(t)
	service := fixture.service(ctx)
	defer service.Close()

	fake := &fakeOverlay{}
	service.overlay = fake
	service.liveOverlayOn = false

	if err := service.Store().UpdateLocalIdentity(ctx, "76561198066742136", "CBatts"); err != nil {
		t.Fatalf("update local identity failed: %v", err)
	}
	if err := service.Store().UpdateLocalGameIdentity(ctx, "local-1", "CBatts"); err != nil {
		t.Fatalf("update local game identity failed: %v", err)
	}

	snapshot := BattleSnapshot{
		Players: []SnapshotPlayer{
			newSnapshotPlayer("local-1", "CBatts", 1),
			newSnapshotPlayer("opp-1", "OpponentOne", 2),
		},
	}
	snapshot.Info.BattleID = "20260419--overlay-002"

	if err := service.handleSnapshot(ctx, snapshot); err != nil {
		t.Fatalf("handle snapshot failed: %v", err)
	}
	if fake.setCalls != 0 {
		t.Fatalf("expected no overlay updates during backfill, got %d", fake.setCalls)
	}
}

func TestHandleLiveLogLineClearsOverlay(t *testing.T) {
	t.Parallel()

	service := &Service{
		overlay:        &fakeOverlay{},
		liveOverlayOn:  true,
		liveSnapActive: true,
	}
	fake := service.overlay.(*fakeOverlay)

	if err := service.handleLiveLogLine("[C] match enter deploy state . round : [1]"); err != nil {
		t.Fatalf("handle live log line failed: %v", err)
	}
	if fake.clearCalls != 1 {
		t.Fatalf("expected clear call on deploy, got %d", fake.clearCalls)
	}
	if service.liveSnapActive {
		t.Fatal("expected live snapshot to be marked inactive on deploy")
	}
}

func TestResumeLiveOverlayUsesActiveSnapshot(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	fixture := newFixture(t)
	service := fixture.service(ctx)
	defer service.Close()

	fake := &fakeOverlay{}
	service.overlay = fake
	service.liveOverlayOn = true
	service.liveSnapActive = true
	service.latestSnapshot = BattleSnapshot{
		Players: []SnapshotPlayer{
			newSnapshotPlayer("local-1", "CBatts", 1),
			newSnapshotPlayer("opp-1", "OpponentOne", 2),
		},
	}
	service.latestSnapshot.Info.BattleID = "20260419--overlay-resume"

	if err := service.Store().UpdateLocalIdentity(ctx, "76561198066742136", "CBatts"); err != nil {
		t.Fatalf("update local identity failed: %v", err)
	}
	if err := service.Store().UpdateLocalGameIdentity(ctx, "local-1", "CBatts"); err != nil {
		t.Fatalf("update local game identity failed: %v", err)
	}

	seedOverlayMatch(t, ctx, service.Store(), NormalizedMatch{
		RecordKey:        "duel-resume",
		PlayedAtUnix:     1710003000,
		Mode:             "duel",
		RawMode:          "duel_record",
		MMRMode:          "duel",
		Result:           "win",
		EloDelta:         intPtr(9),
		MMRAfter:         intPtr(1501),
		MapID:            1031,
		Season:           7,
		ParticipantCount: 2,
		SourceLogPath:    "seed",
		Participants: []NormalizedParticipant{
			{UserID: "local-1", Name: "CBatts", Role: "self", IsLocal: true, Team: intPtr(1)},
			{UserID: "opp-1", Name: "OpponentOne", Role: "opponent", Team: intPtr(2)},
		},
	})

	if err := service.resumeLiveOverlay(ctx); err != nil {
		t.Fatalf("resume live overlay failed: %v", err)
	}
	if fake.setCalls != 1 {
		t.Fatalf("expected 1 overlay update on resume, got %d", fake.setCalls)
	}
	if fake.lastState.BattleID != "20260419--overlay-resume" {
		t.Fatalf("unexpected battle id %q", fake.lastState.BattleID)
	}
}

func TestFindOverlayWindowMatchesExactTitleAndClass(t *testing.T) {
	t.Parallel()

	clients := []hyprClient{
		{Address: "0x1", Class: "brave-browser", Title: "Mechabellum Tracker"},
		{Address: "0x2", Class: "google-chrome", Title: OverlayTitle},
		{Address: "0x3", Class: "brave-127.0.0.1__overlay-Default", Title: OverlayTitle},
	}

	client := findOverlayWindow(clients, "brave")
	if client == nil || client.Address != "0x3" {
		t.Fatalf("expected brave overlay client at 0x3, got %+v", client)
	}
}

func TestOverlayBatchCommands(t *testing.T) {
	t.Parallel()

	commands := overlayBatchCommands("0xabc", overlayBounds{X: 200, Y: 100, Width: 480, Height: 720}, "0xgame")
	if len(commands) != 5 {
		t.Fatalf("expected 5 overlay commands, got %d", len(commands))
	}
	if commands[0] != "dispatch setfloating address:0xabc" {
		t.Fatalf("unexpected first command: %q", commands[0])
	}
	if commands[4] != "dispatch focuswindow address:0xgame" {
		t.Fatalf("unexpected focus command: %q", commands[4])
	}
}

func TestBrowserClassForCommand(t *testing.T) {
	t.Parallel()

	if got := browserClassForCommand("/usr/bin/brave"); got != "brave" {
		t.Fatalf("unexpected brave class %q", got)
	}
	if got := browserClassForCommand("/opt/google/chrome/google-chrome"); got != "chrome" {
		t.Fatalf("unexpected chrome class %q", got)
	}
}

func TestOverlayClassMatchesBrowser(t *testing.T) {
	t.Parallel()

	if !overlayClassMatchesBrowser("brave-127.0.0.1__overlay-Default", "brave") {
		t.Fatal("expected brave app window class to match brave family")
	}
	if !overlayClassMatchesBrowser("google-chrome", "chrome") {
		t.Fatal("expected chrome class to match chrome family")
	}
	if overlayClassMatchesBrowser("firefox", "chrome") {
		t.Fatal("did not expect firefox to match chrome family")
	}
}

type fakeOverlay struct {
	lastState  OverlayState
	setCalls   int
	clearCalls int
}

func (f *fakeOverlay) Start(context.Context) error    { return nil }
func (f *fakeOverlay) Shutdown(context.Context) error { return nil }
func (f *fakeOverlay) SetState(state OverlayState) error {
	f.lastState = cloneOverlayState(state)
	f.setCalls++
	return nil
}
func (f *fakeOverlay) Clear() error { f.clearCalls++; f.lastState = OverlayState{}; return nil }

func seedOverlayMatch(t *testing.T, ctx context.Context, store *Store, match NormalizedMatch) {
	t.Helper()
	if _, err := store.UpsertMatch(ctx, match); err != nil {
		t.Fatalf("seed match failed: %v", err)
	}
}

func newSnapshotPlayer(userID, name string, team int) SnapshotPlayer {
	var player SnapshotPlayer
	player.BaseInfo.UserID = userID
	player.BaseInfo.Team = team
	player.BaseInfo.RiskInfo.Name = name
	return player
}
