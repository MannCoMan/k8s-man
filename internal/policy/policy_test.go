package policy

import (
	"testing"

	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
	"github.com/mirea/k8s-mas/internal/safety"
)

func testPlaybook() *Playbook {
	return &Playbook{
		Rules: []Rule{
			{
				Name: "auto-quarantine-exfiltration", Category: "exfiltration",
				MinSeverity: model.SeverityHigh, MinConfidence: 0.8,
				Mode:         model.DecisionAuto,
				AllowedKinds: []model.ActionKind{model.ActionQuarantinePod},
			},
			{
				Name: "manual-delete-abuse", Category: "abuse",
				MinSeverity: model.SeverityCritical, MinConfidence: 0.85,
				Mode:         model.DecisionManual,
				AllowedKinds: []model.ActionKind{model.ActionDeletePod, model.ActionQuarantinePod},
			},
			{
				Name: "fallback-alert", Category: "*",
				MinSeverity: model.SeverityLow, MinConfidence: 0.3,
				Mode:         model.DecisionAuto,
				AllowedKinds: []model.ActionKind{model.ActionAlertOnly},
			},
		},
	}
}

func TestPolicy_MatchesCategory(t *testing.T) {
	p := New(bus.NewMemBus(), testPlaybook(), nil)
	diag := &model.Diagnosis{
		IncidentID: "i1",
		Severity:   model.SeverityHigh,
		Confidence: 0.9,
		Category:   "exfiltration",
		Candidates: []model.ActionProposal{{
			Kind:   model.ActionQuarantinePod,
			Target: model.Target{Namespace: "demo", Name: "p1"},
		}},
	}
	dec := p.Decide(diag)
	if dec.Policy != "auto-quarantine-exfiltration" {
		t.Fatalf("policy = %q, want auto-quarantine-exfiltration", dec.Policy)
	}
	if dec.Action.Kind != model.ActionQuarantinePod {
		t.Fatalf("action = %q", dec.Action.Kind)
	}
	if dec.Mode != model.DecisionAuto {
		t.Fatalf("mode = %q, want auto", dec.Mode)
	}
}

// Destructive actions on critical incidents must go through manual approval,
// even when confidence is very high.
func TestPolicy_ManualForDeletion(t *testing.T) {
	p := New(bus.NewMemBus(), testPlaybook(), nil)
	diag := &model.Diagnosis{
		IncidentID: "i2",
		Severity:   model.SeverityCritical,
		Confidence: 0.95,
		Category:   "abuse",
		Candidates: []model.ActionProposal{{
			Kind:   model.ActionDeletePod,
			Target: model.Target{Namespace: "demo", Name: "p2"},
		}},
	}
	dec := p.Decide(diag)
	if dec.Mode != model.DecisionManual {
		t.Fatalf("mode = %q, want manual", dec.Mode)
	}
	if dec.Action.Kind != model.ActionDeletePod {
		t.Fatalf("action = %q", dec.Action.Kind)
	}
}

// Confidence below threshold means the specific rule does not fire; the
// generic fallback-alert should catch it and downgrade to alert-only.
func TestPolicy_FallsThroughOnLowConfidence(t *testing.T) {
	p := New(bus.NewMemBus(), testPlaybook(), nil)
	diag := &model.Diagnosis{
		IncidentID: "i3",
		Severity:   model.SeverityHigh,
		Confidence: 0.5, // too low for rule 1
		Category:   "exfiltration",
		Candidates: []model.ActionProposal{
			{Kind: model.ActionQuarantinePod},
			{Kind: model.ActionAlertOnly},
		},
	}
	dec := p.Decide(diag)
	if dec.Policy != "fallback-alert" {
		t.Fatalf("policy = %q, want fallback-alert", dec.Policy)
	}
	if dec.Action.Kind != model.ActionAlertOnly {
		t.Fatalf("action = %q", dec.Action.Kind)
	}
}

// Safety guard downgrades the decision when replica count is 1.
func TestPolicy_WithGuardDowngradesLowReplica(t *testing.T) {
	g := safety.NewGuard()
	g.DeploymentReplicaChecker = func(string, string) (int, error) { return 1, nil }
	p := New(bus.NewMemBus(), testPlaybook(), g)

	// Use a rule that would normally auto-execute a scale-down.
	p.Playbook = &Playbook{Rules: []Rule{{
		Name:         "scale-abusive",
		Category:     "abuse",
		MinSeverity:  model.SeverityHigh,
		Mode:         model.DecisionAuto,
		AllowedKinds: []model.ActionKind{model.ActionScaleDown},
	}}}

	diag := &model.Diagnosis{
		IncidentID: "i4",
		Severity:   model.SeverityHigh,
		Confidence: 0.9,
		Category:   "abuse",
		Candidates: []model.ActionProposal{{
			Kind:   model.ActionScaleDown,
			Target: model.Target{Namespace: "prod", Name: "solo"},
		}},
	}
	dec := p.Decide(diag)
	if dec.Mode != model.DecisionManual {
		t.Fatalf("expected manual downgrade for single-replica, got %q", dec.Mode)
	}
}

// When the candidate list is empty, no rule should match — defensive check.
func TestPolicy_NoCandidatesYieldsIgnore(t *testing.T) {
	p := New(bus.NewMemBus(), testPlaybook(), nil)
	diag := &model.Diagnosis{
		IncidentID: "i5",
		Severity:   model.SeverityHigh,
		Confidence: 0.95,
		Category:   "exfiltration",
		Candidates: nil,
	}
	dec := p.Decide(diag)
	if dec.Mode != model.DecisionIgnore {
		t.Fatalf("expected ignore with no candidates, got %q", dec.Mode)
	}
}
