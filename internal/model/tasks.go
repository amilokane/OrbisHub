package model

import "time"

const (
	TaskTypeAgentUpgrade  = "agent_upgrade"
	TaskTypeKernelInstall = "kernel_install"
	TaskTypeKernelUpgrade = "kernel_upgrade"
	TaskTypeKernelSync    = "kernel_sync"
	TaskTypeKernelRestart = "kernel_restart"
	TaskTypeTuning        = "tuning"
	TaskTypeBlueprint     = "blueprint"
	TaskTypeConfigRestore = "config_restore"
)

const (
	TaskItemQueued           = "queued"
	TaskItemRunning          = "running"
	TaskItemWaitingReconnect = "waiting_reconnect"
	TaskItemPendingVerify    = "pending_verify"
	TaskItemVerified         = "verified"
	TaskItemFailed           = "failed"
	TaskItemRolledBack       = "rolled_back"
	TaskItemSkipped          = "skipped"
	TaskItemCancelled        = "cancelled"
)

type BackgroundTask struct {
	ID                 int64      `json:"id"`
	Type               string     `json:"type"`
	Status             string     `json:"status"` // queued | running | completed | partial_failed | failed | cancelled
	Initiator          string     `json:"initiator"`
	IdempotencyKey     string     `json:"idempotency_key,omitempty"`
	RequestHash        string     `json:"-"`
	TargetVersion      string     `json:"target_version,omitempty"`
	KernelType         string     `json:"kernel_type,omitempty"`
	PayloadJSON        string     `json:"payload_json,omitempty"`
	TotalItems         int        `json:"total_items"`
	CompletedItems     int        `json:"completed_items"`
	FailedItems        int        `json:"failed_items"`
	PendingVerifyItems int        `json:"pending_verify_items"`
	SkippedItems       int        `json:"skipped_items"`
	CancelledItems     int        `json:"cancelled_items"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	FinishedAt         *time.Time `json:"finished_at,omitempty"`
	Items              []TaskItem `json:"items,omitempty"`
}

type TaskItem struct {
	ID              int64  `json:"id"`
	TaskID          int64  `json:"task_id"`
	NodeID          int64  `json:"node_id"`
	NodeName        string `json:"node_name"`
	Status          string `json:"status"`
	Attempt         int    `json:"attempt"`
	ExecutionID     string `json:"execution_id"`
	SessionIDBefore string `json:"session_id_before,omitempty"`
	SessionIDAfter  string `json:"session_id_after,omitempty"`
	FromVersion     string `json:"from_version,omitempty"`
	TargetVersion   string `json:"target_version,omitempty"`
	ActualVersion   string `json:"actual_version,omitempty"`
	Error           string `json:"error,omitempty"`
	Detail          string `json:"detail,omitempty"`
	StartedAt       int64  `json:"started_at,omitempty"`
	UpdatedAt       int64  `json:"updated_at"`
	FinishedAt      int64  `json:"finished_at,omitempty"`
}

type TaskAttempt struct {
	ID            int64  `json:"id"`
	TaskItemID    int64  `json:"task_item_id"`
	Attempt       int    `json:"attempt"`
	ExecutionID   string `json:"execution_id"`
	Status        string `json:"status"`
	ActualVersion string `json:"actual_version,omitempty"`
	Error         string `json:"error,omitempty"`
	Detail        string `json:"detail,omitempty"`
	CreatedAt     int64  `json:"created_at"`
}

type NodeTaskSummary struct {
	TaskID        int64  `json:"task_id"`
	TaskType      string `json:"task_type"`
	Status        string `json:"status"`
	TargetVersion string `json:"target_version,omitempty"`
	Error         string `json:"error,omitempty"`
	UpdatedAt     int64  `json:"updated_at"`
}

type AutoUpdatePolicy struct {
	Enabled        bool      `json:"enabled"`
	Channel        string    `json:"channel"` // stable | pinned
	TargetVersion  string    `json:"target_version,omitempty"`
	WindowStart    string    `json:"window_start,omitempty"` // HH:MM
	WindowEnd      string    `json:"window_end,omitempty"`   // HH:MM
	Timezone       string    `json:"timezone,omitempty"`
	TargetTags     []string  `json:"target_tags"`
	CanaryCount    int       `json:"canary_count"`
	Concurrency    int       `json:"concurrency"`
	PauseOnFailure bool      `json:"pause_on_failure"`
	PausedReason   string    `json:"paused_reason,omitempty"`
	LastRunAt      int64     `json:"last_run_at,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func TaskItemIsTerminal(status string) bool {
	switch status {
	case TaskItemVerified, TaskItemFailed, TaskItemRolledBack, TaskItemSkipped, TaskItemCancelled:
		return true
	default:
		return false
	}
}
