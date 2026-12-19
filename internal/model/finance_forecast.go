package model

type CalendarEvent struct {
	Date      string `json:"date"` // YYYY-MM-DD
	Timestamp int64  `json:"timestamp"`
	Kind      string `json:"kind"` // member_expire | grace_end
	Title     string `json:"title"`
	EntityID  int64  `json:"entity_id"`
}

type TrafficForecast struct {
	Scope                  string  `json:"scope"` // node | user
	EntityID               int64   `json:"entity_id"`
	CycleLimit             int64   `json:"cycle_limit"`
	CycleUsed              int64   `json:"cycle_used"`
	RemainingBytes         int64   `json:"remaining_bytes"`
	CompleteDays           int     `json:"complete_days"`
	SufficientSamples      bool    `json:"sufficient_samples"`
	DailyAvgBytes          float64 `json:"daily_avg_bytes"`
	RemainingDays          float64 `json:"remaining_days"`
	ProjectedCycleEndBytes int64   `json:"projected_cycle_end_bytes"`
	EstimatedDepleteAt     int64   `json:"estimated_deplete_at,omitempty"`
	DepletionRisk          string  `json:"depletion_risk"` // sufficient | at_risk | exhausted | insufficient_samples
	CrossesResetDay        bool    `json:"crosses_reset_day"`
	ResetAt                int64   `json:"reset_at"`
}
