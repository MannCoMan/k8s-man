// Package diagnostician classifies an Incident and proposes remediation candidates.
//
// The current implementation is rule-based: it matches observation kinds and
// labels against a small catalogue of attack patterns. The architecture leaves
// room for swapping in an ML classifier later — the interface is a function
// (Incident) -> Diagnosis.
package diagnostician

import (
	"context"
	"strings"
	"time"

	"github.com/mirea/k8s-mas/internal/agent"
	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
)

// Diagnostician is the agent that produces Diagnosis objects.
type Diagnostician struct {
	*agent.Agent
	Rules []Rule
}

// Rule describes one pattern we know how to recognise.
// Match returns true if the rule fires on an incident, and when it does the
// rule contributes a diagnosis that the agent merges into a final result.
type Rule struct {
	Name       string
	Match      func(*model.Incident) bool
	Category   string
	Severity   model.Severity
	Confidence float64
	RootCause  string
	Evidence   func(*model.Incident) []string
	Actions    func(*model.Incident) []model.ActionProposal
}

// New returns a Diagnostician wired with the default rule set.
func New(b bus.Bus) *Diagnostician {
	return &Diagnostician{
		Agent: agent.New("diagnostician", b),
		Rules: DefaultRules(),
	}
}

// Run subscribes to the Incidents subject and publishes a Diagnosis for each.
func (d *Diagnostician) Run(ctx context.Context) error {
	if err := agent.SubscribeTyped(d.Agent, bus.SubjectIncidents, d.onIncident); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

func (d *Diagnostician) onIncident(ctx context.Context, inc model.Incident) error {
	diag := d.analyse(&inc)
	d.Log.Info("diagnosis",
		"incident_id", inc.ID,
		"severity", diag.Severity,
		"category", diag.Category,
		"candidates", len(diag.Candidates))
	return d.Bus.Publish(ctx, bus.SubjectDiagnoses, diag)
}

// analyse applies every rule and merges the results. If no rule matches, a
// low-severity diagnosis is produced so the policy agent can still decide
// whether to alert.
func (d *Diagnostician) analyse(inc *model.Incident) model.Diagnosis {
	diag := model.Diagnosis{
		IncidentID: inc.ID,
		At:         time.Now().UTC(),
		Severity:   model.SeverityLow,
		Confidence: 0.3,
		Category:   "unclassified",
		RootCause:  "no matching rule",
		Evidence:   []string{},
		Candidates: []model.ActionProposal{},
	}

	topConfidence := 0.0
	for _, r := range d.Rules {
		if !r.Match(inc) {
			continue
		}
		if r.Confidence > topConfidence {
			topConfidence = r.Confidence
			diag.Severity = r.Severity
			diag.Category = r.Category
			diag.RootCause = r.RootCause
		}
		if r.Evidence != nil {
			diag.Evidence = append(diag.Evidence, r.Evidence(inc)...)
		}
		if r.Actions != nil {
			diag.Candidates = append(diag.Candidates, r.Actions(inc)...)
		}
	}
	if topConfidence > 0 {
		diag.Confidence = topConfidence
	}
	return diag
}

// DefaultRules returns the shipped catalogue. Each rule is independent, so new
// patterns can be added without touching the others.
func DefaultRules() []Rule {
	return []Rule{
		{
			Name:       "suspicious-outbound",
			Match:      matchKindContains("Outbound", "UnexpectedConnection", "NetworkPolicy"),
			Category:   "exfiltration",
			Severity:   model.SeverityHigh,
			Confidence: 0.85,
			RootCause:  "pod established an outbound connection outside its allow-list",
			Evidence:   evidenceMessages,
			Actions: func(inc *model.Incident) []model.ActionProposal {
				return []model.ActionProposal{{
					Kind:   model.ActionQuarantinePod,
					Target: inc.Target,
					Reason: "block outbound traffic while investigating",
					Risk:   "pod loses network access; no other pods affected",
				}}
			},
		},
		{
			Name:       "privilege-escalation",
			Match:      matchKindContains("Privilege", "PrivilegeEscalation", "sudo", "setuid"),
			Category:   "abuse",
			Severity:   model.SeverityCritical,
			Confidence: 0.9,
			RootCause:  "process attempted to gain elevated privileges inside the container",
			Evidence:   evidenceMessages,
			Actions: func(inc *model.Incident) []model.ActionProposal {
				return []model.ActionProposal{{
					Kind:   model.ActionDeletePod,
					Target: inc.Target,
					Reason: "replace the compromised pod with a fresh replica",
					Risk:   "brief downtime if replicas=1; controller will recreate",
				}}
			},
		},
		{
			Name:       "cpu-spike",
			Match:      matchKindContains("CPUSpike", "HighCPU"),
			Category:   "abuse",
			Severity:   model.SeverityMedium,
			Confidence: 0.55,
			RootCause:  "container CPU usage exceeded expected baseline",
			Evidence:   evidenceMessages,
			Actions: func(inc *model.Incident) []model.ActionProposal {
				return []model.ActionProposal{{
					Kind:   model.ActionAlertOnly,
					Target: inc.Target,
					Reason: "cpu spikes alone are weak signal; alert an operator",
					Risk:   "none, alert only",
				}}
			},
		},
		{
			Name:       "image-vulnerable",
			Match:      matchKindContains("VulnerableImage", "TrivyReport", "CVE"),
			Category:   "vulnerability",
			Severity:   model.SeverityHigh,
			Confidence: 0.75,
			RootCause:  "image contains a package with a known high-severity CVE",
			Evidence:   evidenceMessages,
			Actions: func(inc *model.Incident) []model.ActionProposal {
				return []model.ActionProposal{{
					Kind:   model.ActionRollbackDeployment,
					Target: inc.Target,
					Reason: "roll back to the previous known-good revision",
					Risk:   "prior revision is usable and loses only the latest changes",
				}}
			},
		},
		{
			Name:       "crashloop",
			Match:      matchKindContains("CrashLoopBackOff", "BackOff"),
			Category:   "misconfig",
			Severity:   model.SeverityLow,
			Confidence: 0.5,
			RootCause:  "container keeps restarting",
			Evidence:   evidenceMessages,
			Actions: func(inc *model.Incident) []model.ActionProposal {
				return []model.ActionProposal{{
					Kind:   model.ActionAlertOnly,
					Target: inc.Target,
					Reason: "crashloops are rarely security incidents; notify owner",
					Risk:   "none",
				}}
			},
		},
	}
}

func matchKindContains(needles ...string) func(*model.Incident) bool {
	return func(inc *model.Incident) bool {
		for _, obs := range inc.Observations {
			for _, n := range needles {
				if strings.Contains(obs.Kind, n) || strings.Contains(obs.Message, n) {
					return true
				}
			}
		}
		return false
	}
}

func evidenceMessages(inc *model.Incident) []string {
	out := []string{}
	for _, obs := range inc.Observations {
		if obs.Message != "" {
			out = append(out, string(obs.Source)+": "+obs.Message)
		}
	}
	return out
}
