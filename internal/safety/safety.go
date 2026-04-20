// Package safety holds the guard that protects the cluster from automated
// remediation that is too aggressive for the situation.
//
// The guard can downgrade an auto decision to manual (require human approval)
// or block it entirely. The rules live close to the action kinds so that any
// new action immediately gets a default policy.
package safety

import (
	"github.com/mirea/k8s-mas/internal/model"
)

// Guard is the blast-radius gate the policy agent consults before committing
// to an auto decision.
type Guard struct {
	// DenyProtectedNamespaces blocks actions in these namespaces outright.
	// Typical values: kube-system, kube-public, and the cluster's
	// infrastructure namespaces.
	DenyProtectedNamespaces map[string]bool

	// MaxAutoSeverity is the highest severity for which the guard is willing
	// to auto-apply actions without a human. Anything above is downgraded to
	// manual. The default is Critical (no downgrade).
	MaxAutoSeverity model.Severity

	// DeploymentReplicaChecker returns the replica count for a Deployment.
	// If a pod-level action affects a deployment with replicas <= 1, the
	// guard downgrades to manual to avoid taking the workload offline.
	DeploymentReplicaChecker func(namespace, name string) (int, error)
}

// NewGuard builds a guard with sensible defaults.
func NewGuard() *Guard {
	return &Guard{
		DenyProtectedNamespaces: map[string]bool{
			"kube-system": true,
			"kube-public": true,
			"mas-system":  true,
		},
		MaxAutoSeverity: model.SeverityCritical,
	}
}

// Downgrade is the main hook. Given a mode the policy agent wants to apply
// and the action+diagnosis context, the guard returns the mode that is
// actually safe. It never upgrades a mode.
func (g *Guard) Downgrade(mode model.DecisionMode, action model.ActionProposal, diag *model.Diagnosis) model.DecisionMode {
	if g == nil {
		return mode
	}

	// Block actions in protected namespaces.
	if g.DenyProtectedNamespaces[action.Target.Namespace] &&
		action.Kind != model.ActionAlertOnly &&
		action.Kind != model.ActionNone {
		return model.DecisionBlock
	}

	// If the diagnosis confidence is low and we were asked to auto-execute
	// something with side effects, require a human instead.
	if mode == model.DecisionAuto && diag.Confidence < 0.7 && hasSideEffects(action.Kind) {
		return model.DecisionManual
	}

	// Respect the max-auto severity bar.
	if mode == model.DecisionAuto && severityAbove(diag.Severity, g.MaxAutoSeverity) {
		return model.DecisionManual
	}

	// Single-replica deployments: deleting or scaling them is disruptive.
	if g.DeploymentReplicaChecker != nil && mode == model.DecisionAuto && disruptive(action.Kind) {
		if r, err := g.DeploymentReplicaChecker(action.Target.Namespace, action.Target.Name); err == nil && r <= 1 {
			return model.DecisionManual
		}
	}

	return mode
}

func hasSideEffects(k model.ActionKind) bool {
	switch k {
	case model.ActionNone, model.ActionAlertOnly:
		return false
	default:
		return true
	}
}

func disruptive(k model.ActionKind) bool {
	switch k {
	case model.ActionDeletePod, model.ActionScaleDown, model.ActionRollbackDeployment,
		model.ActionCordonNode:
		return true
	default:
		return false
	}
}

var severityOrder = map[model.Severity]int{
	model.SeverityLow:      0,
	model.SeverityMedium:   1,
	model.SeverityHigh:     2,
	model.SeverityCritical: 3,
}

func severityAbove(a, b model.Severity) bool {
	return severityOrder[a] > severityOrder[b]
}
