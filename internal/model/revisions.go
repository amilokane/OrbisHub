package model

import "time"

type ConfigRevision struct {
	ID              int64     `json:"id"`
	ObjectType      string    `json:"object_type"` // node | inbound | routing | relay | sub_template | policy_group | tuning
	ObjectID        int64     `json:"object_id"`
	Revision        int64     `json:"revision"`
	Actor           string    `json:"actor"`
	Source          string    `json:"source"` // api | restore | clone
	Summary         string    `json:"summary"`
	SnapshotJSON    string    `json:"snapshot_json"`
	AffectedSummary string    `json:"affected_summary,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type RevisionDiffEntry struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type RevisionRestorePreview struct {
	RevisionID      int64               `json:"revision_id"`
	ObjectType      string              `json:"object_type"`
	ObjectID        int64               `json:"object_id"`
	TargetRevision  int64               `json:"target_revision"`
	CurrentRevision int64               `json:"current_revision"`
	Valid           bool                `json:"valid"`
	Warnings        []string            `json:"warnings,omitempty"`
	Errors          []string            `json:"errors,omitempty"`
	Diff            []RevisionDiffEntry `json:"diff"`
}
