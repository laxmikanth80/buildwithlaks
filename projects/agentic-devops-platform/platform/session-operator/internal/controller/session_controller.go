/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"fmt"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	platformv1alpha1 "github.com/laxmikanth80/buildwithlaks/projects/agentic-devops-platform/platform/session-operator/api/v1alpha1"
)

const (
	// teardownFinalizer blocks deletion of a Session until the drain is done.
	teardownFinalizer = "platform.buildwithlaks.com/teardown"

	// drainPollInterval is how often we re-check while waiting for other
	// controllers (LB controller, EBS CSI, Karpenter) to release AWS resources.
	drainPollInterval = 10 * time.Second

	// defaultDrainTimeout is used only if spec.drainTimeout is empty
	// (the CRD default normally fills it in).
	defaultDrainTimeout = 15 * time.Minute

	argoNamespace  = "argocd"
	argoController = "argocd-application-controller"
	ebsCSIDriver   = "ebs.csi.aws.com"

	// reasonDryRun is the condition and event reason used when spec.dryRun is true.
	reasonDryRun = "DryRun"
)

// Karpenter types are not imported as Go structs: we talk to them as
// "unstructured" objects, so the operator still works when Karpenter is absent.
var (
	nodePoolListGVK  = schema.GroupVersionKind{Group: "karpenter.sh", Version: "v1", Kind: "NodePoolList"}
	nodeClaimListGVK = schema.GroupVersionKind{Group: "karpenter.sh", Version: "v1", Kind: "NodeClaimList"}
)

// SessionReconciler reconciles a Session object
type SessionReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder recorder.EventRecorder
	// Clock is nil in production (real time). Tests inject a fake clock so they
	// can jump past drainTimeout without waiting.
	Clock clock.PassiveClock
}

// +kubebuilder:rbac:groups=platform.buildwithlaks.com,resources=sessions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=platform.buildwithlaks.com,resources=sessions/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=platform.buildwithlaks.com,resources=sessions/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=services;namespaces,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups="",resources=persistentvolumes,verbs=get;list;watch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=karpenter.sh,resources=nodepools,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups=karpenter.sh,resources=nodeclaims,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile is called whenever a Session changes, and again after RequeueAfter.
// It must be idempotent: running it twice in a row gives the same result.
func (r *SessionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var sess platformv1alpha1.Session
	if err := r.Get(ctx, req.NamespacedName, &sess); err != nil {
		// Already gone (e.g. finalizer removed and deleted): nothing to do.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if sess.DeletionTimestamp.IsZero() {
		return r.reconcileActive(ctx, &sess)
	}
	return r.reconcileDelete(ctx, &sess)
}

// reconcileActive: the Session exists and nobody asked to delete it.
func (r *SessionReconciler) reconcileActive(ctx context.Context, sess *platformv1alpha1.Session) (ctrl.Result, error) {
	// AddFinalizer returns true only if it was missing. Save it and stop here:
	// the update itself triggers a fresh Reconcile with the new object.
	if controllerutil.AddFinalizer(sess, teardownFinalizer) {
		return ctrl.Result{}, r.Update(ctx, sess)
	}

	if sess.Status.Phase == platformv1alpha1.PhaseActive &&
		sess.Status.ObservedGeneration == sess.Generation {
		return ctrl.Result{}, nil // nothing changed, avoid a useless write
	}
	sess.Status.Phase = platformv1alpha1.PhaseActive
	sess.Status.ObservedGeneration = sess.Generation
	return ctrl.Result{}, r.Status().Update(ctx, sess)
}

// reconcileDelete: deletionTimestamp is set; our finalizer keeps the object alive
// until every cloud-backed object is gone or the drain times out.
func (r *SessionReconciler) reconcileDelete(ctx context.Context, sess *platformv1alpha1.Session) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	if !controllerutil.ContainsFinalizer(sess, teardownFinalizer) {
		return ctrl.Result{}, nil
	}
	dryRun := sess.Spec.DryRun

	// 1. Start the clock once. Stored in status, so an operator restart keeps it.
	if sess.Status.DrainStartedAt == nil {
		now := metav1.NewTime(r.now())
		sess.Status.DrainStartedAt = &now
		sess.Status.Phase = platformv1alpha1.PhaseDraining
		if err := r.Status().Update(ctx, sess); err != nil {
			return ctrl.Result{}, err
		}
		// Only after the write succeeded: a failed write means a retry, and the
		// retry must not record the event a second time.
		if dryRun {
			r.event(sess, corev1.EventTypeNormal, "DrainStarted", "Session deleted in dry-run mode, nothing will be deleted")
		} else {
			r.event(sess, corev1.EventTypeNormal, "DrainStarted", "Session deleted, draining cloud-backed resources")
		}
	}
	prevPhase := sess.Status.Phase

	// 2. Stop GitOps first, or Argo CD re-creates what we delete.
	gitops, err := r.pauseGitOps(ctx, dryRun)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("pausing gitops: %w", err)
	}
	gitops.ObservedGeneration = sess.Generation
	meta.SetStatusCondition(&sess.Status.Conditions, gitops)

	// 3. Delete (idempotent) and count what is still there.
	left, err := r.drain(ctx, sess.Spec.ProtectedNamespaces, dryRun)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("draining: %w", err)
	}
	sess.Status.Remaining = &left

	timeout := defaultDrainTimeout
	if sess.Spec.DrainTimeout != nil {
		timeout = sess.Spec.DrainTimeout.Duration
	}
	elapsed := r.now().Sub(sess.Status.DrainStartedAt.Time)
	summary := fmt.Sprintf("namespaces=%d loadBalancers=%d volumes=%d nodeClaims=%d",
		left.Namespaces, left.LoadBalancers, left.Volumes, left.NodeClaims)

	// Dry run reports what a real drain would delete, changes nothing, and lets the
	// Session go. Design choice: release the finalizer straight away instead of
	// waiting for drainTimeout. A dry run deletes nothing, so the remaining counts
	// can never fall to zero; waiting would only delay deletion by the full
	// timeout and end with a misleading DrainTimedOut warning. The DryRun event is
	// the durable output, since the Session itself is gone as soon as the
	// finalizer is removed.
	if dryRun {
		// Read before we overwrite it: if a previous attempt already recorded the
		// dry run (and only the finalizer removal failed), do not emit it again.
		prev := meta.FindStatusCondition(sess.Status.Conditions, platformv1alpha1.ConditionDrained)
		alreadyReported := prev != nil && prev.Reason == reasonDryRun

		drained := metav1.Condition{
			Type:               platformv1alpha1.ConditionDrained,
			Status:             metav1.ConditionFalse,
			Reason:             reasonDryRun,
			Message:            "dry run: nothing deleted; would have drained: " + summary,
			ObservedGeneration: sess.Generation,
		}
		meta.SetStatusCondition(&sess.Status.Conditions, drained)
		if err := r.Status().Update(ctx, sess); err != nil {
			// A queued reconcile can read a stale cached Session just after the
			// finalizer removal deleted it; NotFound means there is nothing to do.
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
		if !alreadyReported {
			r.event(sess, corev1.EventTypeNormal, reasonDryRun, "Nothing deleted; would have drained: %s", summary)
		}
		log.Info("Releasing finalizer after dry run", "wouldDrain", summary)
		controllerutil.RemoveFinalizer(sess, teardownFinalizer)
		return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, sess))
	}

	drained := metav1.Condition{Type: platformv1alpha1.ConditionDrained, ObservedGeneration: sess.Generation}
	var evType, evReason, evNote string // recorded below, after the status write
	switch {
	case left == (platformv1alpha1.DrainProgress{}):
		sess.Status.Phase = platformv1alpha1.PhaseDrained
		drained.Status, drained.Reason, drained.Message = metav1.ConditionTrue, "AllReleased", "every cloud-backed object is gone"
		evType, evReason = corev1.EventTypeNormal, "Drained"
		evNote = "Drain finished in " + elapsed.Round(time.Second).String()

	case elapsed >= timeout:
		// Give up, but loudly. Releasing the finalizer lets the teardown continue;
		// the out-of-cluster tag sweep then catches anything that leaked.
		sess.Status.Phase = platformv1alpha1.PhaseDrainTimedOut
		drained.Status, drained.Reason, drained.Message = metav1.ConditionFalse, "Timeout", "gave up, still present: "+summary
		evType, evReason = corev1.EventTypeWarning, "DrainTimedOut"
		evNote = "Gave up after " + timeout.String() + ", still present: " + summary
		log.Info("drain timed out, releasing finalizer", "remaining", summary)

	default:
		// Still waiting on other controllers. Save progress and come back later.
		sess.Status.Phase = platformv1alpha1.PhaseDraining
		drained.Status, drained.Reason, drained.Message = metav1.ConditionFalse, "InProgress", "waiting for: "+summary
		meta.SetStatusCondition(&sess.Status.Conditions, drained)
		if err := r.Status().Update(ctx, sess); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: drainPollInterval}, nil
	}

	// 4. Finished (drained or timed out): record it, then let the object go.
	meta.SetStatusCondition(&sess.Status.Conditions, drained)
	if err := r.Status().Update(ctx, sess); err != nil {
		return ctrl.Result{}, err
	}
	// Record the event once per transition: if removing the finalizer fails
	// below, the retry sees prevPhase == Drained and stays quiet.
	if prevPhase != sess.Status.Phase {
		r.event(sess, evType, evReason, "%s", evNote)
	}
	controllerutil.RemoveFinalizer(sess, teardownFinalizer)
	return ctrl.Result{}, r.Update(ctx, sess)
}

// pauseGitOps scales the Argo CD application controller to 0.
// No Argo CD installed is fine: then there is nothing to pause.
// In dry run it only reports what it would do: scaling to 0 is a mutation too.
func (r *SessionReconciler) pauseGitOps(ctx context.Context, dryRun bool) (metav1.Condition, error) {
	cond := metav1.Condition{Type: platformv1alpha1.ConditionGitOpsPaused, Status: metav1.ConditionTrue}

	var sts appsv1.StatefulSet
	err := r.Get(ctx, client.ObjectKey{Namespace: argoNamespace, Name: argoController}, &sts)
	if apierrors.IsNotFound(err) {
		cond.Reason, cond.Message = "NotInstalled", "Argo CD application controller not found"
		return cond, nil
	}
	if err != nil {
		return cond, err
	}
	if dryRun {
		cond.Status = metav1.ConditionFalse
		cond.Reason, cond.Message = reasonDryRun, "dry run: would scale "+argoController+" to 0"
		return cond, nil
	}

	if ptr.Deref(sts.Spec.Replicas, 1) != 0 {
		patch := client.MergeFrom(sts.DeepCopy())
		sts.Spec.Replicas = ptr.To[int32](0)
		if err := r.Patch(ctx, &sts, patch); err != nil {
			return cond, err
		}
	}
	cond.Reason, cond.Message = "ScaledToZero", argoController+" scaled to 0"
	return cond, nil
}

// drain deletes everything that owns an AWS resource and counts what still exists.
// Calling it again is safe: objects already being deleted are only counted.
func (r *SessionReconciler) drain(ctx context.Context, protected []string, dryRun bool) (platformv1alpha1.DrainProgress, error) {
	var p platformv1alpha1.DrainProgress

	// Load balancers: LoadBalancer Services (NLBs) in every namespace, protected ones too.
	var svcs corev1.ServiceList
	if err := r.List(ctx, &svcs); err != nil {
		return p, err
	}
	for i := range svcs.Items {
		if svcs.Items[i].Spec.Type != corev1.ServiceTypeLoadBalancer {
			continue
		}
		p.LoadBalancers++
		if err := r.deleteOnce(ctx, &svcs.Items[i], dryRun); err != nil {
			return p, err
		}
	}

	// Ingresses (each can own an ALB), in every namespace.
	var ings networkingv1.IngressList
	if err := r.List(ctx, &ings); err != nil {
		return p, err
	}
	for i := range ings.Items {
		p.LoadBalancers++
		if err := r.deleteOnce(ctx, &ings.Items[i], dryRun); err != nil {
			return p, err
		}
	}

	// Workload namespaces. Deleting one cascades to its pods, PVCs and services.
	var nss corev1.NamespaceList
	if err := r.List(ctx, &nss); err != nil {
		return p, err
	}
	for i := range nss.Items {
		if slices.Contains(protected, nss.Items[i].Name) {
			continue
		}
		p.Namespaces++
		if err := r.deleteOnce(ctx, &nss.Items[i], dryRun); err != nil {
			return p, err
		}
	}

	// Karpenter: delete NodePools, then wait for their NodeClaims (EC2 instances) to go.
	claims, err := r.drainKarpenter(ctx, dryRun)
	if err != nil {
		return p, err
	}
	p.NodeClaims = claims

	// Volumes: EBS volumes the CSI driver will delete. We only count them; the
	// namespace cascade deletes their PVCs. Volumes claimed from protected
	// namespaces are skipped, they can never drain (the tag sweep reports them).
	var pvs corev1.PersistentVolumeList
	if err := r.List(ctx, &pvs); err != nil {
		return p, err
	}
	for i := range pvs.Items {
		pv := &pvs.Items[i]
		if pv.Spec.CSI == nil || pv.Spec.CSI.Driver != ebsCSIDriver ||
			pv.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
			continue
		}
		if pv.Spec.ClaimRef != nil && slices.Contains(protected, pv.Spec.ClaimRef.Namespace) {
			continue
		}
		p.Volumes++
	}
	return p, nil
}

// drainKarpenter returns how many NodeClaims are left. Without Karpenter it returns 0.
func (r *SessionReconciler) drainKarpenter(ctx context.Context, dryRun bool) (int32, error) {
	pools := &unstructured.UnstructuredList{}
	pools.SetGroupVersionKind(nodePoolListGVK)
	if err := r.List(ctx, pools); err != nil {
		if meta.IsNoMatchError(err) {
			return 0, nil // the CRD does not exist: Karpenter is not installed
		}
		return 0, err
	}
	for i := range pools.Items {
		if err := r.deleteOnce(ctx, &pools.Items[i], dryRun); err != nil {
			return 0, err
		}
	}

	claims := &unstructured.UnstructuredList{}
	claims.SetGroupVersionKind(nodeClaimListGVK)
	if err := r.List(ctx, claims); err != nil {
		return 0, err
	}
	var n int32
	for range claims.Items {
		n++
	}
	return n, nil
}

// deleteOnce deletes obj unless it is already being deleted. NotFound is success.
// In dry run it deletes nothing.
func (r *SessionReconciler) deleteOnce(ctx context.Context, obj client.Object, dryRun bool) error {
	if dryRun {
		return nil
	}
	if !obj.GetDeletionTimestamp().IsZero() {
		return nil
	}
	err := r.Delete(ctx, obj, client.PropagationPolicy(metav1.DeletePropagationBackground))
	return client.IgnoreNotFound(err)
}

// event records a Kubernetes Event on the Session (visible in kubectl describe).
func (r *SessionReconciler) event(sess *platformv1alpha1.Session, eventType, reason, note string, args ...any) {
	if r.Recorder == nil {
		return // unit tests may not set a recorder
	}
	r.Recorder.Eventf(sess, nil, eventType, reason, "Teardown", note, args...)
}

// SetupWithManager sets up the controller with the Manager.
func (r *SessionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&platformv1alpha1.Session{}).
		Named("session").
		Complete(r)
}

// now returns the current time from the injected clock, or real time.
func (r *SessionReconciler) now() time.Time {
	if r.Clock == nil {
		return time.Now()
	}
	return r.Clock.Now()
}
