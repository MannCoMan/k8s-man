// Package policy holds the policy agent that turns a Diagnosis into a Decision.
//
// A Playbook is a YAML file that maps (category, min_severity, min_confidence)
// tuples onto a mode (auto, manual, ignore). The policy agent picks the best
// matching rule and pairs it with the highest-ranked action candidate the
// diagnostician proposed.
package policy

import (
	"context"
	"errors"
	"os"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/mirea/k8s-mas/internal/agent"
	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
	"github.com/mirea/k8s-mas/internal/safety"
)

// Rule is one entry from the playbook.
type Rule struct {
	Name          string             `yaml:"name"`
	Category      string             `yaml:"category"`
	MinSeverity   model.Severity     `yaml:"min_severity"`
	MinConfidence float64            `yaml:"min_confidence"`
	Mode          model.DecisionMode `yaml:"mode"`
	AllowedKinds  []model.ActionKind `yaml:"allowed_kinds"`
	BlockedKinds  []model.ActionKind `yaml:"blocked_kinds"`
}

// Playbook is an ordered list of rules. Rules are evaluated top to bottom;
// the first matching rule wins, so put most specific rules first.
type Playbook struct {
	Rules []Rule `yaml:"rules"`
}

// LoadPlaybook reads a playbook from disk.
func LoadPlaybook(path string) (*Playbook, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pb Playbook
	if err := yaml.Unmarshal(data, &pb); err != nil {
		return nil, err
	}
	return &pb, nil
}

// Agent is the policy decision agent.
type Agent struct {
	*agent.Agent
	Playbook *Playbook
	Safety   *safety.Guard
}

// New constructs the policy agent with a loaded playbook and a safety guard.
func New(b bus.Bus, pb *Playbook, guard *safety.Guard) *Agent {
	return &Agent{
		Agent:    agent.New("policy", b),
		Playbook: pb,
		Safety:   guard,
	}
}

// Run subscribes to diagnoses and publishes a decision for each.
func (p *Agent) Run(ctx context.Context) error {
	if p.Playbook == nil || len(p.Playbook.Rules) == 0 {
		return errors.New("policy: empty playbook")
	}
	if err := agent.SubscribeTyped(p.Agent, bus.SubjectDiagnoses, p.onDiagnosis); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

func (p *Agent) onDiagnosis(ctx context.Context, diag model.Diagnosis) error {
	dec := p.Decide(&diag)
	p.Log.Info("decision",
		"incident_id", dec.IncidentID,
		"mode", dec.Mode,
		"action", dec.Action.Kind,
		"policy", dec.Policy)
	return p.Bus.Publish(ctx, bus.SubjectDecisions, dec)
}

// Decide applies the playbook to a diagnosis. Exposed for unit tests.
func (p *Agent) Decide(diag *model.Diagnosis) model.Decision {
	dec := model.Decision{
		IncidentID: diag.IncidentID,
		At:         time.Now().UTC(),
		Mode:       model.DecisionIgnore,
		Policy:     "default-ignore",
		Reason:     "no matching rule",
	}

	for _, rule := range p.Playbook.Rules {
		if !ruleMatches(rule, diag) {
			continue
		}
		action := pickAction(diag.Candidates, rule)
		if action == nil {
			continue
		}

		// Safety guard can downgrade auto to manual if the blast radius is
		// too large, or to block if the action is outright disallowed.
		finalMode := rule.Mode
		if p.Safety != nil {
			finalMode = p.Safety.Downgrade(finalMode, *action, diag)
		}

		dec.Mode = finalMode
		dec.Action = *action
		dec.Policy = rule.Name
		dec.Reason = "matched: " + rule.Name
		return dec
	}
	return dec
}

func ruleMatches(rule Rule, diag *model.Diagnosis) bool {
	if rule.Category != "" && rule.Category != "*" && rule.Category != diag.Category {
		return false
	}
	if !severityGte(diag.Severity, rule.MinSeverity) {
		return false
	}
	if diag.Confidence < rule.MinConfidence {
		return false
	}
	return true
}

// pickAction selects one action candidate that is allowed by the rule.
// Preference is given to actions listed in AllowedKinds (rank 0, 1, 2, ...);
// actions in BlockedKinds are rejected outright.
func pickAction(cands []model.ActionProposal, rule Rule) *model.ActionProposal {
	if len(cands) == 0 {
		return nil
	}
	blocked := map[model.ActionKind]bool{}
	for _, b := range rule.BlockedKinds {
		blocked[b] = true
	}
	rank := map[model.ActionKind]int{}
	for i, a := range rule.AllowedKinds {
		rank[a] = i
	}

	filtered := make([]model.ActionProposal, 0, len(cands))
	for _, c := range cands {
		if blocked[c.Kind] {
			continue
		}
		if len(rule.AllowedKinds) > 0 {
			if _, ok := rank[c.Kind]; !ok {
				continue
			}
		}
		filtered = append(filtered, c)
	}
	if len(filtered) == 0 {
		return nil
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		ri, iok := rank[filtered[i].Kind]
		rj, jok := rank[filtered[j].Kind]
		switch {
		case iok && jok:
			return ri < rj
		case iok:
			return true
		case jok:
			return false
		default:
			return false
		}
	})
	a := filtered[0]
	return &a
}

var severityOrder = map[model.Severity]int{
	model.SeverityLow:      0,
	model.SeverityMedium:   1,
	model.SeverityHigh:     2,
	model.SeverityCritical: 3,
}

func severityGte(a, b model.Severity) bool {
	return severityOrder[a] >= severityOrder[b]
}
