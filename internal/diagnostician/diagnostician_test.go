package diagnostician

import (
	"testing"
	"time"

	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
)

func mkIncident(kinds ...string) *model.Incident {
	obs := make([]model.Observation, 0, len(kinds))
	for _, k := range kinds {
		obs = append(obs, model.Observation{
			ID:        "o-" + k,
			Timestamp: time.Now(),
			Source:    model.SourceRuntime,
			Kind:      k,
			Target:    model.Target{Namespace: "demo", Kind: "Pod", Name: "victim"},
			Message:   "message containing " + k,
		})
	}
	return &model.Incident{
		ID:           "inc-1",
		OpenedAt:     time.Now(),
		LastSeen:     time.Now(),
		Target:       model.Target{Namespace: "demo", Kind: "Pod", Name: "victim"},
		Title:        "test",
		Observations: obs,
	}
}

func TestDiagnostician_SuspiciousOutbound(t *testing.T) {
	d := New(bus.NewMemBus())
	diag := d.analyse(mkIncident("UnexpectedConnection"))
	if diag.Category != "exfiltration" {
		t.Fatalf("category = %q, want exfiltration", diag.Category)
	}
	if diag.Severity != model.SeverityHigh {
		t.Fatalf("severity = %q, want high", diag.Severity)
	}
	if len(diag.Candidates) != 1 || diag.Candidates[0].Kind != model.ActionQuarantinePod {
		t.Fatalf("expected quarantine-pod candidate, got %+v", diag.Candidates)
	}
}

func TestDiagnostician_PrivilegeEscalation(t *testing.T) {
	d := New(bus.NewMemBus())
	diag := d.analyse(mkIncident("PrivilegeEscalation"))
	if diag.Category != "abuse" {
		t.Fatalf("category = %q, want abuse", diag.Category)
	}
	if diag.Severity != model.SeverityCritical {
		t.Fatalf("severity = %q, want critical", diag.Severity)
	}
}

func TestDiagnostician_VulnerableImage(t *testing.T) {
	d := New(bus.NewMemBus())
	diag := d.analyse(mkIncident("VulnerableImage"))
	if diag.Category != "vulnerability" {
		t.Fatalf("category = %q, want vulnerability", diag.Category)
	}
	if diag.Candidates[0].Kind != model.ActionRollbackDeployment {
		t.Fatalf("expected rollback-deployment, got %q", diag.Candidates[0].Kind)
	}
}

func TestDiagnostician_Unclassified(t *testing.T) {
	d := New(bus.NewMemBus())
	diag := d.analyse(mkIncident("SomeUnknownThing"))
	if diag.Severity != model.SeverityLow || diag.Category != "unclassified" {
		t.Fatalf("expected low/unclassified, got sev=%q cat=%q", diag.Severity, diag.Category)
	}
}

// Prefer the highest-confidence rule when several match.
func TestDiagnostician_PicksHighestConfidence(t *testing.T) {
	d := New(bus.NewMemBus())
	// Both cpu-spike (0.55) and privilege-escalation (0.9) would match.
	diag := d.analyse(mkIncident("CPUSpike", "PrivilegeEscalation"))
	if diag.Severity != model.SeverityCritical {
		t.Fatalf("expected critical (from privilege-escalation), got %q", diag.Severity)
	}
}
