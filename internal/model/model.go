// Package model describes the data objects that flow between agents.
//
// The pipeline is: Observation -> Incident -> Diagnosis -> Decision -> ActionResult.
// Each agent consumes one object type and publishes the next one to the bus.
package model

import (
	"time"
)

// Severity describes how critical an incident is.
type Severity string

const (
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
)

// Source identifies where an Observation originated.
type Source string

const (
	SourceK8sEvents Source = "k8s-events"
	SourceMetrics   Source = "metrics"
	SourceAudit     Source = "audit"
	SourceRuntime   Source = "runtime" // Falco, Tetragon
	SourceAdmission Source = "admission"
)

// Target points to the Kubernetes object an Observation is about.
// All fields are optional; the more are filled in, the more specific the target.
type Target struct {
	Cluster   string `json:"cluster,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Kind      string `json:"kind,omitempty"` // Pod, Deployment, Node, ...
	Name      string `json:"name,omitempty"`
	UID       string `json:"uid,omitempty"`
	Container string `json:"container,omitempty"`
}

// Observation is a single data point reported by an observer agent.
// Observations are the lowest-level signal and are usually noisy — the
// correlator agent groups them into incidents.
type Observation struct {
	ID        string            `json:"id"`
	Timestamp time.Time         `json:"ts"`
	Source    Source            `json:"source"`
	Kind      string            `json:"kind"` // e.g. "FailedMount", "CPUSpike"
	Target    Target            `json:"target"`
	Labels    map[string]string `json:"labels,omitempty"`
	Message   string            `json:"message,omitempty"`
	Score     float64           `json:"score,omitempty"` // 0..1 anomaly score if available
	Raw       map[string]any    `json:"raw,omitempty"`
}

// Incident is a correlated group of observations that appear to describe
// the same security event.
type Incident struct {
	ID           string        `json:"id"`
	OpenedAt     time.Time     `json:"opened_at"`
	LastSeen     time.Time     `json:"last_seen"`
	Target       Target        `json:"target"`
	Title        string        `json:"title"`
	Observations []Observation `json:"observations"`
	Tags         []string      `json:"tags,omitempty"`
	Status       string        `json:"status"` // open, diagnosed, decided, acting, resolved
}

// Diagnosis is the diagnostician's analysis of an incident.
// It enriches the incident with severity, a suspected root cause, and a
// set of remediation candidates that the policy agent can choose from.
type Diagnosis struct {
	IncidentID    string           `json:"incident_id"`
	At            time.Time        `json:"at"`
	Severity      Severity         `json:"severity"`
	Confidence    float64          `json:"confidence"` // 0..1
	Category      string           `json:"category"`   // vulnerability, exfiltration, abuse, misconfig, ...
	RootCause     string           `json:"root_cause"`
	Evidence      []string         `json:"evidence,omitempty"`
	Candidates    []ActionProposal `json:"candidates"`
	PolicyContext map[string]any   `json:"policy_context,omitempty"`
}

// ActionKind lists the remediation verbs the system knows how to execute.
type ActionKind string

const (
	ActionNone               ActionKind = "none"
	ActionAlertOnly          ActionKind = "alert"
	ActionQuarantinePod      ActionKind = "quarantine-pod"      // apply deny-all NetworkPolicy
	ActionDeletePod          ActionKind = "delete-pod"          // kubectl delete pod
	ActionCordonNode         ActionKind = "cordon-node"         // kubectl cordon
	ActionScaleDown          ActionKind = "scale-down"          // scale deployment to 0 or previous
	ActionRollbackDeployment ActionKind = "rollback-deployment" // revert to previous revision
	ActionRevokeToken        ActionKind = "revoke-token"        // invalidate ServiceAccount token
	ActionPatchPolicy        ActionKind = "patch-policy"        // tighten OPA / NetworkPolicy
)

// ActionProposal is one remediation candidate.
// The policy agent picks at most one candidate per decision.
type ActionProposal struct {
	Kind         ActionKind     `json:"kind"`
	Target       Target         `json:"target"`
	Params       map[string]any `json:"params,omitempty"`
	Reason       string         `json:"reason"`
	Risk         string         `json:"risk"` // short human-readable blast-radius note
	ReversibleIn time.Duration  `json:"reversible_in,omitempty"`
}

// DecisionMode describes what the policy agent decided to do.
type DecisionMode string

const (
	DecisionAuto   DecisionMode = "auto"   // execute without waiting
	DecisionManual DecisionMode = "manual" // surface for human approval
	DecisionIgnore DecisionMode = "ignore" // too low severity or below threshold
	DecisionBlock  DecisionMode = "block"  // safety guard refused
)

// Decision is the policy agent's verdict on a diagnosis.
type Decision struct {
	IncidentID string         `json:"incident_id"`
	At         time.Time      `json:"at"`
	Mode       DecisionMode   `json:"mode"`
	Action     ActionProposal `json:"action,omitempty"`
	Policy     string         `json:"policy"` // name of policy rule that fired
	Reason     string         `json:"reason"`
	ApproverID string         `json:"approver_id,omitempty"` // set after human approval
}

// ActionResult is what the executor reports back after trying to perform
// a remediation. It is the terminal object of the pipeline.
type ActionResult struct {
	IncidentID string        `json:"incident_id"`
	At         time.Time     `json:"at"`
	Kind       ActionKind    `json:"kind"`
	Target     Target        `json:"target"`
	Success    bool          `json:"success"`
	Message    string        `json:"message"`
	Rollback   *RollbackInfo `json:"rollback,omitempty"`
}

// RollbackInfo stores the data needed to undo an executed action.
// The executor persists this before applying the action; if the action
// turns out to be wrong, the supervisor can call back to restore state.
type RollbackInfo struct {
	Kind        ActionKind        `json:"kind"`
	StoredAt    time.Time         `json:"stored_at"`
	Manifest    string            `json:"manifest,omitempty"` // original YAML
	Annotations map[string]string `json:"annotations,omitempty"`
}
