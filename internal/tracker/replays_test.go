package tracker

import (
	"path/filepath"
	"testing"
)

func TestParseReplayFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "2013_20260419--201441295_[CBatts]VS[johnnykottak].grbr")
	writeReplayFixture(t, path, "20260419--201441295", []ReplayParticipant{
		{UserID: "local-1", Name: "CBatts"},
		{UserID: "opp-1", Name: "johnnykottak"},
	})

	meta, err := ParseReplayFile(path)
	if err != nil {
		t.Fatalf("parse replay failed: %v", err)
	}
	if meta.BattleID != "20260419--201441295" {
		t.Fatalf("expected battle id 20260419--201441295, got %q", meta.BattleID)
	}
	if len(meta.Participants) != 2 {
		t.Fatalf("expected 2 participants, got %d", len(meta.Participants))
	}
	if meta.Participants[0].Name != "CBatts" || meta.Participants[1].Name != "johnnykottak" {
		t.Fatalf("unexpected participants: %+v", meta.Participants)
	}
}
