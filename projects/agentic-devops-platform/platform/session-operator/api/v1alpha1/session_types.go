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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// A Session represents one on-demand EKS session. It is cluster-scoped and there is
// one per cluster. Deleting it drains every Kubernetes object whose controller owns AWS
// resources (load balancers, EBS volumes, Karpenter nodes) BEFORE the cluster is
// destroyed: our finalizer keeps the Session alive until the drain is done.

// Condition types reported in status.conditions.
const (
	// ConditionGitOpsPaused is True once Argo CD can no longer recreate what we delete.
	ConditionGitOpsPaused = "GitOpsPaused"
	// ConditionDrained is True once nothing that owns AWS resources is left.
	ConditionDrained = "Drained"
)

// SessionPhase is a one-word summary of the Session, for humans and printer columns.
// Conditions carry the detail; the phase is derived from them.
// +kubebuilder:validation:Enum=Active;Draining;Drained;DrainTimedOut
type SessionPhase string

const (
	PhaseActive        SessionPhase = "Active"
	PhaseDraining      SessionPhase = "Draining"
	PhaseDrained       SessionPhase = "Drained"
	PhaseDrainTimedOut SessionPhase = "DrainTimedOut"
)

// SessionSpec is the desired state: what the owner (a human or the cost guardian) wants.
type SessionSpec struct {
	// keepUntil asks the cost guardian to keep the session running until this time.
	// Empty means no request: the guardian decides on its own.
	// +optional
	KeepUntil *metav1.Time `json:"keepUntil,omitempty"`

	// drainTimeout is how long the drain waits for other controllers' finalizers.
	// After that the Session gives up (phase DrainTimedOut) and lets deletion continue,
	// so a stuck controller can never block a teardown forever. The out-of-cluster
	// sweep still catches anything left behind.
	// +kubebuilder:default="15m"
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('1m') && duration(self) <= duration('1h')",message="drainTimeout must be between 1m and 1h"
	// +optional
	DrainTimeout *metav1.Duration `json:"drainTimeout,omitempty"`

	// protectedNamespaces are never drained: the controllers that do the cleanup run there.
	// +kubebuilder:default={"kube-system","kube-public","kube-node-lease","default","karpenter","argocd","session-operator-system"}
	// +kubebuilder:validation:MaxItems=32
	// +listType=set
	// +optional
	ProtectedNamespaces []string `json:"protectedNamespaces,omitempty"`

	// dryRun reports what a drain would delete and leaves everything in place.
	// +kubebuilder:default=false
	// +optional
	DryRun bool `json:"dryRun,omitempty"`
}

// DrainProgress counts what is still waiting for its controller to clean up AWS.
type DrainProgress struct {
	// namespaces still terminating.
	Namespaces int32 `json:"namespaces"`
	// loadBalancers: Services of type LoadBalancer and Ingresses still present.
	LoadBalancers int32 `json:"loadBalancers"`
	// volumes: PersistentVolumes still present (EBS volumes not yet deleted).
	Volumes int32 `json:"volumes"`
	// nodeClaims: Karpenter nodes not yet terminated.
	NodeClaims int32 `json:"nodeClaims"`
}

// SessionStatus is the observed state: written only by the operator.
type SessionStatus struct {
	// phase summarises the Session. See conditions for the detail.
	// +optional
	Phase SessionPhase `json:"phase,omitempty"`

	// drainStartedAt is stored, not kept in memory, so the drain timeout still holds
	// if the operator restarts mid-drain.
	// +optional
	DrainStartedAt *metav1.Time `json:"drainStartedAt,omitempty"`

	// remaining is what the drain is still waiting for.
	// +optional
	Remaining *DrainProgress `json:"remaining,omitempty"`

	// observedGeneration is the spec generation the operator last acted on.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// conditions follow the standard Kubernetes convention (type, status, reason, message).
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=sess
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Keep-Until",type=string,JSONPath=`.spec.keepUntil`
// +kubebuilder:printcolumn:name="LBs",type=integer,JSONPath=`.status.remaining.loadBalancers`,priority=1
// +kubebuilder:printcolumn:name="NS",type=integer,JSONPath=`.status.remaining.namespaces`,priority=1
// +kubebuilder:printcolumn:name="Volumes",type=integer,JSONPath=`.status.remaining.volumes`,priority=1
// +kubebuilder:printcolumn:name="Nodes",type=integer,JSONPath=`.status.remaining.nodeClaims`,priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Session is the Schema for the sessions API
type Session struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Session
	// +required
	Spec SessionSpec `json:"spec"`

	// status defines the observed state of Session
	// +optional
	Status SessionStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// SessionList contains a list of Session
type SessionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Session `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Session{}, &SessionList{})
		return nil
	})
}
