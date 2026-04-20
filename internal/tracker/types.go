package tracker

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	DefaultInstallDir = "/home/chris/.local/share/Steam/steamapps/common/Mechabellum"
	DefaultDBPath     = "./tracker.db"
	DefaultExportDir  = "./exports"
	DefaultLogPath    = "./tracker.log"
)

type Config struct {
	InstallDir     string
	DBPath         string
	ExportDir      string
	LogPath        string
	OverlayMode    string
	BrowserCommand string
	OverlayPort    int
}

func (c Config) WithDefaults() Config {
	if c.InstallDir == "" {
		c.InstallDir = DefaultInstallDir
	}
	if c.DBPath == "" {
		c.DBPath = DefaultDBPath
	}
	if c.ExportDir == "" {
		c.ExportDir = DefaultExportDir
	}
	return c
}

type LocalAccount struct {
	ID              int64
	PlatformID      string
	GameUserID      string
	DisplayName     string
	CurrentEloDuel  *int
	CurrentEloTeam  *int
	CurrentEloChaos *int
}

type RiskInfo struct {
	Name string `json:"name"`
}

type PlayerRef struct {
	UserID   string   `json:"userid"`
	RiskInfo RiskInfo `json:"riskInfo"`
	Index    *int     `json:"index,omitempty"`
}

type LobbyRecord struct {
	Players []PlayerRef `json:"players"`
	Win     int         `json:"win"`
	Index   *int        `json:"index,omitempty"`
}

type EventRecord struct {
	ID      int64       `json:"id"`
	Round   int         `json:"round"`
	Players []PlayerRef `json:"players"`
	Win     int         `json:"win"`
	Index   *int        `json:"index,omitempty"`
}

type MatchRecord struct {
	Point    int          `json:"point"`
	Time     int64        `json:"time"`
	EloPoint *int         `json:"eloPoint,omitempty"`
	MapID    int          `json:"mapId"`
	Season   int          `json:"season"`
	IsFun    bool         `json:"isFun,omitempty"`
	Reason   *int         `json:"reason,omitempty"`
	Lobby    *LobbyRecord `json:"lobby,omitempty"`
	Match    *EventRecord `json:"match,omitempty"`
}

type FPOutline struct {
	Records []MatchRecord `json:"records"`
}

type MemberSummary struct {
	UserID        string     `json:"userid"`
	RiskInfo      RiskInfo   `json:"riskInfo"`
	EloScore      *int       `json:"eloScore,omitempty"`
	EloScore2v2   *int       `json:"eloScore2v2,omitempty"`
	EloScoreChaos *int       `json:"eloScoreChaos,omitempty"`
	FPOutline     *FPOutline `json:"fpOutline,omitempty"`
}

type SnapshotPlayer struct {
	BaseInfo struct {
		UserID      string   `json:"userid"`
		Index       *int     `json:"index,omitempty"`
		Team        int      `json:"team"`
		RankPoint   *int     `json:"rankPoint,omitempty"`
		EloScore    *int     `json:"eloScore,omitempty"`
		EloScore2v2 *int     `json:"eloScore2v2,omitempty"`
		RiskInfo    RiskInfo `json:"riskInfo"`
	} `json:"baseInfo"`
}

type BattleSnapshot struct {
	Players []SnapshotPlayer `json:"players"`
	Info    struct {
		BattleID string `json:"BattleID"`
		MapID    int    `json:"MapID"`
		Type     int    `json:"Type"`
		SubType  int    `json:"SubType"`
	} `json:"info"`
}

type ScoreUpdate struct {
	EloScore      *int `json:"eloScore,omitempty"`
	EloScore2v2   *int `json:"eloScore2v2,omitempty"`
	EloScoreChaos *int `json:"eloScoreChaos,omitempty"`
}

type ReplayMetadata struct {
	BattleID     string
	Path         string
	Participants []ReplayParticipant
}

type ReplayParticipant struct {
	UserID string
	Name   string
}

type NormalizedParticipant struct {
	UserID    string
	Name      string
	SeatIndex *int
	Team      *int
	Role      string
	IsLocal   bool
	RawJSON   string
}

type NormalizedMatch struct {
	RecordKey        string
	BattleID         string
	ReplayPath       string
	PlayedAtUnix     int64
	Mode             string
	RawMode          string
	MMRMode          string
	Result           string
	PointsDelta      int
	EloDelta         *int
	MMRAfter         *int
	MapID            int
	Season           int
	IsFun            bool
	ParticipantCount int
	WinnerTeam       *int
	SourceLogPath    string
	RawJSON          string
	Participants     []NormalizedParticipant
}

func participantName(p PlayerRef) string {
	return strings.TrimSpace(p.RiskInfo.Name)
}

func inferMode(record MatchRecord) string {
	if record.Match != nil {
		return "event"
	}
	count := len(recordPlayers(record)) + 1
	switch {
	case count <= 2:
		return "duel"
	case count >= 3:
		return "team"
	default:
		return "unknown"
	}
}

func inferMMRMode(record MatchRecord) string {
	if record.EloPoint == nil || record.IsFun {
		return ""
	}
	switch inferMode(record) {
	case "duel":
		return "duel"
	case "team":
		return "team"
	default:
		return ""
	}
}

func inferResult(record MatchRecord) string {
	switch recordWin(record) {
	case 1:
		return "win"
	case -1:
		return "loss"
	default:
		return "unknown"
	}
}

func recordPlayers(record MatchRecord) []PlayerRef {
	if record.Lobby != nil {
		return record.Lobby.Players
	}
	if record.Match != nil {
		return record.Match.Players
	}
	return nil
}

func recordWin(record MatchRecord) int {
	if record.Lobby != nil {
		return record.Lobby.Win
	}
	if record.Match != nil {
		return record.Match.Win
	}
	return 0
}

func localSeatIndex(record MatchRecord) *int {
	if record.Lobby != nil {
		return record.Lobby.Index
	}
	if record.Match != nil {
		return record.Match.Index
	}
	return nil
}

func recordKey(localName string, record MatchRecord) string {
	type part struct {
		UserID string `json:"user_id"`
		Name   string `json:"name"`
		Index  *int   `json:"index,omitempty"`
	}

	players := recordPlayers(record)
	fp := make([]part, 0, len(players))
	for _, player := range players {
		fp = append(fp, part{
			UserID: strings.TrimSpace(player.UserID),
			Name:   participantName(player),
			Index:  player.Index,
		})
	}

	sort.Slice(fp, func(i, j int) bool {
		left := fp[i].UserID + "|" + fp[i].Name
		right := fp[j].UserID + "|" + fp[j].Name
		return left < right
	})

	payload := map[string]any{
		"local":     strings.TrimSpace(localName),
		"time":      record.Time,
		"map_id":    record.MapID,
		"season":    record.Season,
		"is_fun":    record.IsFun,
		"mode":      inferMode(record),
		"result":    inferResult(record),
		"point":     record.Point,
		"elo_point": record.EloPoint,
		"players":   fp,
	}

	data, _ := json.Marshal(payload)
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func normalizeRecord(local LocalAccount, record MatchRecord, sourceLogPath string, rawJSON string) NormalizedMatch {
	localName := strings.TrimSpace(local.DisplayName)
	if localName == "" {
		localName = "Local Player"
	}

	mode := inferMode(record)
	mmrMode := inferMMRMode(record)
	result := inferResult(record)
	players := recordPlayers(record)

	participants := make([]NormalizedParticipant, 0, len(players)+1)
	participants = append(participants, NormalizedParticipant{
		UserID:    strings.TrimSpace(local.GameUserID),
		Name:      localName,
		SeatIndex: localSeatIndex(record),
		Role:      "self",
		IsLocal:   true,
	})

	for _, player := range players {
		role := "unknown"
		if mode == "duel" {
			role = "opponent"
		}
		raw, _ := json.Marshal(player)
		participants = append(participants, NormalizedParticipant{
			UserID:    strings.TrimSpace(player.UserID),
			Name:      participantName(player),
			SeatIndex: player.Index,
			Role:      role,
			IsLocal:   false,
			RawJSON:   string(raw),
		})
	}

	return NormalizedMatch{
		RecordKey:        recordKey(localName, record),
		PlayedAtUnix:     record.Time,
		Mode:             mode,
		RawMode:          fmt.Sprintf("%s_record", mode),
		MMRMode:          mmrMode,
		Result:           result,
		PointsDelta:      record.Point,
		EloDelta:         record.EloPoint,
		MapID:            record.MapID,
		Season:           record.Season,
		IsFun:            record.IsFun,
		ParticipantCount: len(participants),
		SourceLogPath:    sourceLogPath,
		RawJSON:          rawJSON,
		Participants:     participants,
	}
}
