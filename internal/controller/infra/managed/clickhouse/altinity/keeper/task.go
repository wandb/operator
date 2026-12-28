package keeper

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	chkv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	"github.com/wandb/operator/pkg/vendored/altinity-clickhouse/common/types"
)

// taskIDPrefix keeps our IDs clear of the "auto-" ones clickhouse-operator
// generates, which it leaves out of the diff that decides whether to reconcile.
const taskIDPrefix = "wandb-"

// SpecTaskID derives the Altinity task ID for an installation spec from its
// content, so the same spec always asks for the same task. clickhouse-operator
// copies spec.taskID into its status when it starts reconciling that spec,
// which is the only link the API offers between a Completed status and the spec
// it completed. The spec must be passed with its own taskID unset.
func SpecTaskID(spec any) (*types.Id, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, fmt.Errorf("hashing installation spec: %w", err)
	}
	sum := sha256.Sum256(raw)
	return (*types.Id)(types.NewString(taskIDPrefix + hex.EncodeToString(sum[:8]))), nil
}

// InstallationProgress is what an Altinity installation reports about the spec
// it was last handed. The CHI and CHK statuses carry the same fields.
type InstallationProgress struct {
	// DesiredTaskID is spec.taskID; empty for an installation written before
	// task IDs were stamped, which cannot be correlated.
	DesiredTaskID string
	// TaskID is status.taskID: the task clickhouse-operator last started.
	TaskID string
	Status string
	Pods   []string
}

// unfinishedTask reports why the status does not yet vouch for the current
// spec, or "" once clickhouse-operator completed the task that spec asks for.
func (p InstallationProgress) unfinishedTask() string {
	if p.Status == chkv1.StatusInProgress {
		return "clickhouse-operator reconcile in progress"
	}
	if p.DesiredTaskID == "" {
		return ""
	}
	// A Completed status left over from the previous spec: the operator has not
	// picked this one up, and the pods it lists are the fleet about to change.
	if p.TaskID != p.DesiredTaskID {
		return fmt.Sprintf("clickhouse-operator has not started task %s", p.DesiredTaskID)
	}
	if p.Status != chkv1.StatusCompleted {
		return fmt.Sprintf("clickhouse-operator has not completed task %s (status %q)", p.DesiredTaskID, p.Status)
	}
	return ""
}
