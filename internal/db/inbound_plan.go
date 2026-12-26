package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

type InboundPlan struct {
	Inbounds                []model.Inbound
	Deployment              model.InboundDeployment
	ItemStatus              string
	ItemKeys                []string
	CertFingerprint         string
	InitExecutionID         string
	Routing                 *model.NodeRouting
	Latency                 *model.NodeLatencyTargets
	AdminID                 int64
	Scope, Key, RequestHash string
	Result                  func([]model.Inbound, model.InboundDeployment) any
}

func (s *Store) CommitInboundPlan(ctx context.Context, plan InboundPlan) ([]model.Inbound, model.InboundDeployment, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, model.InboundDeployment{}, err
	}
	defer tx.Rollback()
	created, dep, err := plan.apply(tx)
	if err != nil {
		return nil, model.InboundDeployment{}, err
	}
	if err = tx.Commit(); err != nil {
		return nil, model.InboundDeployment{}, err
	}
	return created, dep, nil
}

func (plan InboundPlan) apply(tx *sql.Tx) ([]model.Inbound, model.InboundDeployment, error) {
	dep := plan.Deployment
	if plan.Key != "" && plan.Result == nil {
		return nil, dep, errors.New("missing idempotency result builder")
	}
	for _, inbound := range plan.Inbounds {
		if inbound.NodeID != dep.NodeID || inbound.Enabled && dep.Kind == "" {
			return nil, dep, errors.New("invalid inbound deployment target")
		}
	}
	if plan.Routing != nil {
		if err := setNodeRouting(tx, dep.NodeID, plan.Routing); err != nil {
			return nil, dep, err
		}
	}
	if plan.Latency != nil {
		if err := setNodeLatencyTargets(tx, dep.NodeID, plan.Latency); err != nil {
			return nil, dep, err
		}
	}
	created, err := createInboundsTx(tx, plan.Inbounds)
	if err != nil {
		return nil, dep, err
	}
	if dep.Kind != "" {
		items := make([]model.InboundDeploymentItem, 0, len(created)+len(dep.Items))
		for index, inbound := range created {
			item := model.InboundDeploymentItem{InboundID: inbound.ID, Name: inbound.Name, KernelType: inbound.KernelType, Protocol: inbound.Protocol, Port: inbound.Port, Status: plan.ItemStatus, PublishStatus: model.PublishStatusPending}
			if index < len(plan.ItemKeys) {
				item.ItemKey = plan.ItemKeys[index]
			}
			if inbound.CertID != nil {
				item.CertFingerprint = plan.CertFingerprint
			}
			if !inbound.Enabled {
				item.Status = "saved"
			}
			items = append(items, item)
		}
		dep.Items = append(items, dep.Items...)
		dep, err = createInboundDeploymentTx(tx, dep)
		if err != nil {
			return nil, dep, err
		}
	}
	ids := make([]int64, 0, len(created))
	for index := range created {
		ids = append(ids, created[index].ID)
		if created[index].Enabled || dep.Kind == "" {
			created[index].PublishStatus = model.PublishStatusPending
			created[index].DeploymentID = dep.ID
		}
	}
	if plan.InitExecutionID != "" {
		raw, err := json.Marshal(ids)
		if err != nil {
			return nil, dep, err
		}
		result, err := tx.Exec(`UPDATE node_initializations SET status='verifying',progress_json=json_set(progress_json,'$.created_inbound_ids',json(?),'$.deployment_id',?,'$.applied_routing',json(?),'$.applied_latency',json(?)),updated_at=?,version=version+1 WHERE node_id=? AND execution_id=? AND status='running'`, string(raw), dep.ID, strconv.FormatBool(plan.Routing != nil), strconv.FormatBool(plan.Latency != nil), time.Now().Unix(), dep.NodeID, plan.InitExecutionID)
		if err != nil {
			return nil, dep, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return nil, dep, err
		}
		if count != 1 {
			return nil, dep, ErrInitVersionConflict
		}
	}
	if plan.Key != "" {
		if err := saveInboundIdempotencyTx(tx, plan.AdminID, plan.Scope, dep.NodeID, plan.Key, plan.RequestHash, dep.ID, plan.Result(created, dep)); err != nil {
			return nil, dep, err
		}
	}
	return created, dep, nil
}
