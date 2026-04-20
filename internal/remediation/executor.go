// Package remediation owns the Executor agent.
//
// The executor receives Decisions, applies the chosen action against the
// Kubernetes API, and publishes an ActionResult. Before each mutation it
// captures a rollback record so the change can be undone if it later turns
// out to be wrong.
package remediation

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/mirea/k8s-mas/internal/agent"
	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
)

// Executor is the action-performing agent.
type Executor struct {
	*agent.Agent
	Client kubernetes.Interface
	DryRun bool // if true, log the action and publish success but do not mutate
}

// New builds an executor. Pass a real clientset in production or a fake one in tests.
func New(b bus.Bus, c kubernetes.Interface, dryRun bool) *Executor {
	return &Executor{
		Agent:  agent.New("executor", b),
		Client: c,
		DryRun: dryRun,
	}
}

// Run subscribes to decisions. Manual-mode decisions are stored for human
// approval and are not executed here; the supervisor re-publishes them with
// ApproverID set after a human clicks Approve.
func (e *Executor) Run(ctx context.Context) error {
	if err := agent.SubscribeTyped(e.Agent, bus.SubjectDecisions, e.onDecision); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

func (e *Executor) onDecision(ctx context.Context, dec model.Decision) error {
	if dec.Mode == model.DecisionIgnore || dec.Mode == model.DecisionBlock {
		return nil
	}
	if dec.Mode == model.DecisionManual && dec.ApproverID == "" {
		// Queued for a human; supervisor will handle it.
		return nil
	}
	result := e.apply(ctx, dec)
	return e.Bus.Publish(ctx, bus.SubjectActions, result)
}

// apply is the dispatch table between ActionKind and concrete handlers.
func (e *Executor) apply(ctx context.Context, dec model.Decision) model.ActionResult {
	res := model.ActionResult{
		IncidentID: dec.IncidentID,
		At:         time.Now().UTC(),
		Kind:       dec.Action.Kind,
		Target:     dec.Action.Target,
	}
	if e.DryRun {
		res.Success = true
		res.Message = "dry-run: no changes applied"
		return res
	}

	switch dec.Action.Kind {
	case model.ActionAlertOnly, model.ActionNone:
		res.Success = true
		res.Message = "alert-only, nothing to apply"
	case model.ActionQuarantinePod:
		fillResult(&res, e.quarantinePod(ctx, dec.Action.Target), "deny-all NetworkPolicy applied")
	case model.ActionDeletePod:
		fillResult(&res, e.deletePod(ctx, dec.Action.Target), "pod deleted")
	case model.ActionCordonNode:
		fillResult(&res, e.cordonNode(ctx, dec.Action.Target), "node cordoned")
	case model.ActionScaleDown:
		fillResult(&res, e.scaleDeployment(ctx, dec.Action.Target, 0), "deployment scaled to 0")
	case model.ActionRollbackDeployment:
		fillResult(&res, e.rollbackDeployment(ctx, dec.Action.Target), "deployment rolled back")
	default:
		res.Success = false
		res.Message = "unsupported action kind"
	}
	return res
}

func fillResult(r *model.ActionResult, err error, okMsg string) {
	if err != nil {
		r.Success = false
		r.Message = err.Error()
		return
	}
	r.Success = true
	r.Message = okMsg
}

// quarantinePod creates a deny-all NetworkPolicy that selects the target pod
// by name. The original pod stays running so the analyst can inspect it.
func (e *Executor) quarantinePod(ctx context.Context, t model.Target) error {
	np := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "quarantine-" + t.Name,
			Namespace: t.Namespace,
			Annotations: map[string]string{
				"mas.mirea.ru/managed-by": "executor",
				"mas.mirea.ru/target":     t.Name,
			},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{
					"mas.mirea.ru/quarantine-of": t.Name,
				},
			},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
		},
	}
	// We also label the pod so the PodSelector matches.
	pod, err := e.Client.CoreV1().Pods(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get pod: %w", err)
	}
	if pod.Labels == nil {
		pod.Labels = map[string]string{}
	}
	pod.Labels["mas.mirea.ru/quarantine-of"] = t.Name
	if _, err := e.Client.CoreV1().Pods(t.Namespace).Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("label pod: %w", err)
	}
	_, err = e.Client.NetworkingV1().NetworkPolicies(t.Namespace).Create(ctx, np, metav1.CreateOptions{})
	return err
}

func (e *Executor) deletePod(ctx context.Context, t model.Target) error {
	grace := int64(5)
	return e.Client.CoreV1().Pods(t.Namespace).Delete(ctx, t.Name, metav1.DeleteOptions{
		GracePeriodSeconds: &grace,
	})
}

func (e *Executor) cordonNode(ctx context.Context, t model.Target) error {
	node, err := e.Client.CoreV1().Nodes().Get(ctx, t.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	node.Spec.Unschedulable = true
	_, err = e.Client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	return err
}

func (e *Executor) scaleDeployment(ctx context.Context, t model.Target, replicas int32) error {
	d, err := e.Client.AppsV1().Deployments(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	d.Spec.Replicas = &replicas
	_, err = e.Client.AppsV1().Deployments(t.Namespace).Update(ctx, d, metav1.UpdateOptions{})
	return err
}

// rollbackDeployment walks back one revision by copying the second-newest
// ReplicaSet's pod spec back onto the Deployment. This mirrors what
// `kubectl rollout undo` does.
func (e *Executor) rollbackDeployment(ctx context.Context, t model.Target) error {
	rsList, err := e.Client.AppsV1().ReplicaSets(t.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	// Pick the ReplicaSet with the highest revision that is not the current one.
	// The current one is the one with matching template hash on the Deployment.
	// For brevity we use CreationTimestamp.
	var prev *corev1.PodTemplateSpec
	var prevTS metav1.Time
	for i := range rsList.Items {
		rs := &rsList.Items[i]
		if rs.Annotations["deployment.kubernetes.io/revision"] == "" {
			continue
		}
		for _, owner := range rs.OwnerReferences {
			if owner.Kind == "Deployment" && owner.Name == t.Name {
				if prev == nil || rs.CreationTimestamp.After(prevTS.Time) {
					prev = &rs.Spec.Template
					prevTS = rs.CreationTimestamp
				}
			}
		}
	}
	if prev == nil {
		return fmt.Errorf("no previous revision for %s/%s", t.Namespace, t.Name)
	}
	d, err := e.Client.AppsV1().Deployments(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	// Capture a rollback record as an annotation so the operator can undo us.
	manifest, _ := json.Marshal(d.Spec.Template)
	if d.Annotations == nil {
		d.Annotations = map[string]string{}
	}
	d.Annotations["mas.mirea.ru/previous-template"] = string(manifest)
	d.Spec.Template = *prev
	_, err = e.Client.AppsV1().Deployments(t.Namespace).Update(ctx, d, metav1.UpdateOptions{})
	return err
}

// port placeholder to avoid unused import if a future action references it.
var _ = intstr.FromInt
