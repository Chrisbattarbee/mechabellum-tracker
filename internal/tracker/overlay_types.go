package tracker

const (
	OverlayModeHyprBrowser = "hypr-browser"
	OverlayTitle           = "Mechabellum Tracker Overlay"
)

type LiveMatchState struct {
	BattleID    string
	Mode        string
	MapID       int
	Opponents   []LiveOpponent
	GeneratedAt int64
}

type LiveOpponent struct {
	UserID string
	Name   string
	Team   int
}

type OverlayState struct {
	Visible     bool                  `json:"visible"`
	Mode        string                `json:"mode"`
	BattleID    string                `json:"battle_id"`
	GeneratedAt int64                 `json:"generated_at"`
	Opponents   []OverlayOpponentCard `json:"opponents"`
}

type OverlayOpponentCard struct {
	UserID        string               `json:"user_id"`
	Name          string               `json:"name"`
	Matches       int                  `json:"matches"`
	Wins          int                  `json:"wins"`
	Losses        int                  `json:"losses"`
	TotalEloDelta int                  `json:"total_elo_delta"`
	LastSeenAt    int64                `json:"last_seen_at"`
	Recent        []OverlayRecentMatch `json:"recent"`
}

type OverlayRecentMatch struct {
	PlayedAt int64  `json:"played_at"`
	Result   string `json:"result"`
	EloDelta int    `json:"elo_delta"`
	MMRAfter int    `json:"mmr_after"`
	MapID    int    `json:"map_id"`
}
