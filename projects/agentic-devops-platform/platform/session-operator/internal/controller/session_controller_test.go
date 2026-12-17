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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/events"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/laxmikanth80/buildwithlaks/projects/agentic-devops-platform/platform/session-operator/api/v1alpha1"
)

// envtest runs a real API server and etcd, but NO controllers: no namespace
// controller, no garbage collector, no AWS Load Balancer Controller. These tests
// call Reconcile directly (one call = one pass of the loop) and play the other
// controllers by hand, which makes every step explicit and deterministic.

const (
	sessionName     = "adp-eks"
	workloadNS      = "demo"
	fakeLBFinalizer = "lb.example/cleanup" // stands in for the AWS LB controller's finalizer
)

var _ = Describe("Session controller", func() {
	var (
		r         *SessionReconciler
		clk       *clocktesting.FakeClock
		rec       *events.FakeRecorder
		clientset *kubernetes.Clientset
		key       = types.NamespacedName{Name: sessionName}
	)

	// ---- helpers ------------------------------------------------------------

	reconcileOnce := func() ctrl.Result {
		GinkgoHelper()
		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		return res
	}

	getSession := func() *platformv1alpha1.Session {
		GinkgoHelper()
		s := &platformv1alpha1.Session{}
		Expect(k8sClient.Get(ctx, key, s)).To(Succeed())
		return s
	}

	sessionGone := func() bool {
		return apierrors.IsNotFound(k8sClient.Get(ctx, key, &platformv1alpha1.Session{}))
	}

	// createSession creates the Session and runs the two passes that make it Active.
	createSession := func(mutate func(*platformv1alpha1.Session)) {
		GinkgoHelper()
		s := &platformv1alpha1.Session{ObjectMeta: metav1.ObjectMeta{Name: sessionName}}
		if mutate != nil {
			mutate(s)
		}
		Expect(k8sClient.Create(ctx, s)).To(Succeed())
		reconcileOnce() // pass 1: adds the finalizer
		reconcileOnce() // pass 2: sets phase Active
	}

	deleteSession := func() {
		GinkgoHelper()
		Expect(k8sClient.Delete(ctx, &platformv1alpha1.Session{ObjectMeta: metav1.ObjectMeta{Name: sessionName}})).To(Succeed())
	}

	createLBService := func(ns, name string, finalizers ...string) {
		GinkgoHelper()
		Expect(k8sClient.Create(ctx, &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Finalizers: finalizers},
			Spec: corev1.ServiceSpec{
				Type:  corev1.ServiceTypeLoadBalancer,
				Ports: []corev1.ServicePort{{Port: 80}},
			},
		})).To(Succeed())
	}

	getObj := func(obj client.Object, ns, name string) error {
		return k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, obj)
	}

	// releaseFakeLB plays the AWS LB controller: "NLB deleted, finalizer removed".
	releaseFakeLB := func(ns, name string) {
		GinkgoHelper()
		svc := &corev1.Service{}
		if apierrors.IsNotFound(getObj(svc, ns, name)) {
			return
		}
		if controllerutil.RemoveFinalizer(svc, fakeLBFinalizer) {
			Expect(client.IgnoreNotFound(k8sClient.Update(ctx, svc))).To(Succeed())
		}
	}

	// finishNamespace plays the namespace controller: empty spec.finalizers, then delete.
	finishNamespace := func(name string) {
		GinkgoHelper()
		ns := &corev1.Namespace{}
		if apierrors.IsNotFound(getObj(ns, "", name)) {
			return
		}
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, ns))).To(Succeed())
		// Delete changed the object (deletionTimestamp, resourceVersion): re-read it,
		// or Finalize fails with a Conflict on the stale copy.
		if apierrors.IsNotFound(getObj(ns, "", name)) {
			return
		}
		ns.Spec.Finalizers = nil
		_, err := clientset.CoreV1().Namespaces().Finalize(ctx, ns, metav1.UpdateOptions{})
		Expect(client.IgnoreNotFound(err)).To(Succeed())
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, ns))).To(Succeed())
		Eventually(func() bool { return apierrors.IsNotFound(getObj(&corev1.Namespace{}, "", name)) }).
			Should(BeTrue(), "namespace %s should be gone", name)
	}

	// recordedEvents empties the fake recorder without blocking.
	recordedEvents := func() []string {
		var out []string
		for {
			select {
			case e := <-rec.Events:
				out = append(out, e)
			default:
				return out
			}
		}
	}

	drainedCondition := func(s *platformv1alpha1.Session) *metav1.Condition {
		return meta.FindStatusCondition(s.Status.Conditions, platformv1alpha1.ConditionDrained)
	}

	// ---- setup / cleanup ----------------------------------------------------

	BeforeEach(func() {
		var err error
		clientset, err = kubernetes.NewForConfig(cfg)
		Expect(err).NotTo(HaveOccurred())

		clk = clocktesting.NewFakeClock(time.Now())
		rec = events.NewFakeRecorder(100)
		r = &SessionReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), Recorder: rec, Clock: clk}

		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: workloadNS}})).To(Succeed())
	})

	AfterEach(func() {
		// Leave the API server empty for the next test, whatever this one did.
		if s := (&platformv1alpha1.Session{}); k8sClient.Get(ctx, key, s) == nil {
			if controllerutil.RemoveFinalizer(s, teardownFinalizer) {
				Expect(client.IgnoreNotFound(k8sClient.Update(ctx, s))).To(Succeed())
			}
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, s))).To(Succeed())
		}
		Eventually(sessionGone).Should(BeTrue())

		var svcs corev1.ServiceList
		Expect(k8sClient.List(ctx, &svcs)).To(Succeed())
		for i := range svcs.Items {
			if svcs.Items[i].Spec.Type == corev1.ServiceTypeLoadBalancer {
				releaseFakeLB(svcs.Items[i].Namespace, svcs.Items[i].Name)
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &svcs.Items[i]))).To(Succeed())
			}
		}
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Namespace: argoNamespace, Name: argoController},
		}))).To(Succeed())
		finishNamespace(workloadNS)
	})

	// ---- tests --------------------------------------------------------------

	It("adds the teardown finalizer and marks the Session Active", func() {
		createSession(nil)

		s := getSession()
		Expect(s.Finalizers).To(ContainElement(teardownFinalizer))
		Expect(s.Status.Phase).To(Equal(platformv1alpha1.PhaseActive))
		Expect(s.Status.ObservedGeneration).To(Equal(s.Generation))
		Expect(s.Spec.DrainTimeout.Duration).To(Equal(15*time.Minute), "CRD default applied by the API server")

		By("a third pass changes nothing (idempotent, no useless writes)")
		rv := s.ResourceVersion
		reconcileOnce()
		Expect(getSession().ResourceVersion).To(Equal(rv))
		Expect(recordedEvents()).To(BeEmpty())
	})

	It("waits for a held load balancer, then releases the Session", func() {
		createLBService(workloadNS, "web", fakeLBFinalizer) // held by "the LB controller"
		createLBService("default", "edge")                  // LB in a protected namespace
		createSession(nil)
		deleteSession()

		By("pass 1 deletes everything; pass 2 counts what is still held")
		reconcileOnce()
		res := reconcileOnce()
		Expect(res.RequeueAfter).To(Equal(drainPollInterval))

		s := getSession()
		Expect(s.Status.Phase).To(Equal(platformv1alpha1.PhaseDraining))
		Expect(*s.Status.Remaining).To(Equal(platformv1alpha1.DrainProgress{Namespaces: 1, LoadBalancers: 1}))
		Expect(s.Finalizers).To(ContainElement(teardownFinalizer), "finalizer must hold the Session")
		Expect(drainedCondition(s).Reason).To(Equal("InProgress"))

		By("protected namespace survives, its load balancer does not")
		ns := &corev1.Namespace{}
		Expect(getObj(ns, "", "default")).To(Succeed())
		Expect(ns.DeletionTimestamp).To(BeNil())
		Expect(apierrors.IsNotFound(getObj(&corev1.Service{}, "default", "edge"))).To(BeTrue())

		By("playing the LB controller and the namespace controller")
		releaseFakeLB(workloadNS, "web")
		finishNamespace(workloadNS)

		reconcileOnce()
		Expect(sessionGone()).To(BeTrue(), "finalizer removed, Session deleted")
		Expect(recordedEvents()).To(ConsistOf(
			HavePrefix("Normal DrainStarted"),
			HavePrefix("Normal Drained"), // exactly once: the duplicate-event bug stays fixed
		))
	})

	It("gives up after drainTimeout and releases the finalizer anyway", func() {
		createLBService(workloadNS, "web", fakeLBFinalizer)
		createSession(func(s *platformv1alpha1.Session) {
			s.Spec.DrainTimeout = &metav1.Duration{Duration: time.Minute}
		})
		deleteSession()
		reconcileOnce()
		Expect(getSession().Status.Phase).To(Equal(platformv1alpha1.PhaseDraining))

		By("jumping the fake clock past the timeout")
		clk.Step(2 * time.Minute)
		reconcileOnce()

		Expect(sessionGone()).To(BeTrue())
		Expect(recordedEvents()).To(ConsistOf(
			HavePrefix("Normal DrainStarted"),
			And(HavePrefix("Warning DrainTimedOut"), ContainSubstring("loadBalancers=1")),
		))

		By("the leak is real: the Service is still held (the tag sweep's job)")
		svc := &corev1.Service{}
		Expect(getObj(svc, workloadNS, "web")).To(Succeed())
		Expect(svc.DeletionTimestamp).NotTo(BeNil())
	})

	It("in dry run reports what it would drain and deletes nothing", func() {
		createLBService(workloadNS, "web", fakeLBFinalizer)
		createLBService("default", "edge")
		createSession(func(s *platformv1alpha1.Session) { s.Spec.DryRun = true })
		deleteSession()

		reconcileOnce()
		Expect(sessionGone()).To(BeTrue(), "dry run releases at once")

		for _, o := range []struct{ ns, name string }{{workloadNS, "web"}, {"default", "edge"}} {
			svc := &corev1.Service{}
			Expect(getObj(svc, o.ns, o.name)).To(Succeed())
			Expect(svc.DeletionTimestamp).To(BeNil(), "%s/%s must not be deleted", o.ns, o.name)
		}
		ns := &corev1.Namespace{}
		Expect(getObj(ns, "", workloadNS)).To(Succeed())
		Expect(ns.DeletionTimestamp).To(BeNil())

		Expect(recordedEvents()).To(ConsistOf(
			And(HavePrefix("Normal DrainStarted"), ContainSubstring("dry-run")),
			And(HavePrefix("Normal DryRun"), ContainSubstring("loadBalancers=2")),
		))
	})

	It("pauses Argo CD before draining", func() {
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: argoNamespace},
		}))).To(Succeed())
		labels := map[string]string{"app": argoController}
		Expect(k8sClient.Create(ctx, &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Namespace: argoNamespace, Name: argoController},
			Spec: appsv1.StatefulSetSpec{
				Replicas: ptr.To[int32](1),
				Selector: &metav1.LabelSelector{MatchLabels: labels},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: labels},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "busybox"}}},
				},
			},
		})).To(Succeed())

		createSession(nil)
		deleteSession()
		reconcileOnce()

		sts := &appsv1.StatefulSet{}
		Expect(getObj(sts, argoNamespace, argoController)).To(Succeed())
		Expect(*sts.Spec.Replicas).To(BeZero())

		cond := meta.FindStatusCondition(getSession().Status.Conditions, platformv1alpha1.ConditionGitOpsPaused)
		Expect(cond).NotTo(BeNil())
		Expect(cond.Reason).To(Equal("ScaledToZero"))
	})

	It("ignores a Session that no longer exists", func() {
		Expect(reconcileOnce()).To(Equal(ctrl.Result{}))
	})
})
