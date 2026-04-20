package safety

import (
	"errors"
	"testing"

	"github.com/mirea/k8s-mas/internal/model"
)

func TestGuard_BlocksProtectedNamespace(t *testing.T) {
	g := NewGuard()
	a := model.ActionProposal{
		Kind:   model.ActionDeletePod,
		Target: model.Target{Namespace: "kube-system", Name: "kube-proxy-abc"},
	}
	diag := &model.Diagnosis{Severity: model.SeverityCritical, Confidence: 0.99}

	mode := g.Downgrade(model.DecisionAuto, a, diag)
	if mode != model.DecisionBlock {
		t.Fatalf("expected block for kube-system, got %q", mode)
	}
}

// Alert-only actions are safe even in protected namespaces.
func TestGuard_AllowsAlertInProtected(t *testing.T) {
	g := NewGuard()
	a := model.ActionProposal{
		Kind:   model.ActionAlertOnly,
		Target: model.Target{Namespace: "kube-system", Name: "whatever"},
	}
	diag := &model.Diagnosis{Severity: model.SeverityMedium, Confidence: 0.6}

	if got := g.Downgrade(model.DecisionAuto, a, diag); got != model.DecisionAuto {
		t.Fatalf("alert-only should stay auto, got %q", got)
	}
}

func TestGuard_DowngradesLowConfidence(t *testing.T) {
	g := NewGuard()
	a := model.ActionProposal{
		Kind:   model.ActionDeletePod,
		Target: model.Target{Namespace: "prod", Name: "app-1"},
	}
	diag := &model.Diagnosis{Severity: model.SeverityHigh, Confidence: 0.5}

	if got := g.Downgrade(model.DecisionAuto, a, diag); got != model.DecisionManual {
		t.Fatalf("expected manual for low-confidence destructive action, got %q", got)
	}
}

func TestGuard_RespectsReplicaChecker(t *testing.T) {
	g := NewGuard()
	g.DeploymentReplicaChecker = func(ns, name string) (int, error) {
		if ns == "prod" && name == "only-one" {
			return 1, nil
		}
		return 3, nil
	}
	a := model.ActionProposal{
		Kind:   model.ActionScaleDown,
		Target: model.Target{Namespace: "prod", Name: "only-one"},
	}
	diag := &model.Diagnosis{Severity: model.SeverityHigh, Confidence: 0.95}

	if got := g.Downgrade(model.DecisionAuto, a, diag); got != model.DecisionManual {
		t.Fatalf("single-replica deploy should require manual, got %q", got)
	}
}

// If the replica checker errors, the guard must not assume safety; it falls
// through to the original mode (the error is logged by the caller).
func TestGuard_ReplicaCheckerErrorFallsThrough(t *testing.T) {
	g := NewGuard()
	g.DeploymentReplicaChecker = func(string, string) (int, error) {
		return 0, errors.New("api error")
	}
	a := model.ActionProposal{
		Kind:   model.ActionScaleDown,
		Target: model.Target{Namespace: "prod", Name: "x"},
	}
	diag := &model.Diagnosis{Severity: model.SeverityHigh, Confidence: 0.95}

	if got := g.Downgrade(model.DecisionAuto, a, diag); got != model.DecisionAuto {
		t.Fatalf("expected fall-through to auto on checker error, got %q", got)
	}
}

func TestGuard_NilGuardIsIdentity(t *testing.T) {
	var g *Guard
	a := model.ActionProposal{Kind: model.ActionDeletePod}
	diag := &model.Diagnosis{Severity: model.SeverityCritical, Confidence: 0.99}
	if got := g.Downgrade(model.DecisionAuto, a, diag); got != model.DecisionAuto {
		t.Fatalf("nil guard should not change mode, got %q", got)
	}
}
