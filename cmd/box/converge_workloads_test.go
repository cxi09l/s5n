package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const (
	stackedTransmission = "cri-containerd.apparmor.d//&transmission-daemon (enforce)"
	harmlessUnconfined  = "cri-containerd.apparmor.d//&unconfined (enforce)"
)

func readyDeployment(name string) *appsv1.Deployment {
	one := int32(1)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "seedbox", Generation: 1},
		Spec:       appsv1.DeploymentSpec{Replicas: &one},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1,
		},
	}
}

func readyStatefulSet(name string) *appsv1.StatefulSet {
	one := int32(1)
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "seedbox", Generation: 1},
		Spec:       appsv1.StatefulSetSpec{Replicas: &one},
		Status: appsv1.StatefulSetStatus{
			ObservedGeneration: 1, UpdatedReplicas: 1, ReadyReplicas: 1,
			CurrentRevision: "r1", UpdateRevision: "r1",
		},
	}
}

func appPod(name, app, uid, ownerKind, owner string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "seedbox", UID: types.UID(uid),
			Labels: map[string]string{"s5n.io/app": app},
			OwnerReferences: []metav1.OwnerReference{
				{Kind: ownerKind, Name: owner},
			},
		},
	}
}

func readyPod(pod *corev1.Pod) *corev1.Pod {
	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	return pod
}

func unreadyPod(pod *corev1.Pod) *corev1.Pod {
	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse}}
	return pod
}

// replaceOnDelete simulates the workload controller replacing a deleted pod:
// it checks the UID precondition, removes the old pod, and creates the
// replacement in the same namespace.
func replaceOnDelete(cs *fake.Clientset, oldName string, oldUID types.UID, replacement *corev1.Pod) {
	cs.PrependReactor("delete", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		da, ok := action.(k8stesting.DeleteAction)
		if !ok || da.GetName() != oldName {
			return false, nil, nil
		}
		pre := da.GetDeleteOptions().Preconditions
		if pre == nil || pre.UID == nil || *pre.UID != oldUID {
			return true, nil, fmt.Errorf("delete %s preconditions = %#v, want UID %s", oldName, pre, oldUID)
		}
		resource := corev1.SchemeGroupVersion.WithResource("pods")
		if err := cs.Tracker().Delete(resource, da.GetNamespace(), oldName); err != nil {
			return true, nil, err
		}
		if err := cs.Tracker().Create(resource, replacement, da.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, nil, nil
	})
}

func TestStackedHostProfile(t *testing.T) {
	for _, tc := range []struct {
		label string
		want  string
		ok    bool
	}{
		{stackedTransmission, "transmission-daemon", true},
		{harmlessUnconfined, "", false},
		{"cri-containerd.apparmor.d (enforce)", "", false},
		{"s5n-runtime (unconfined)", "", false},
		{"cri-containerd.apparmor.d//&hostname (enforce)", "hostname", true},
	} {
		got, ok := stackedHostProfile(tc.label)
		if got != tc.want || ok != tc.ok {
			t.Errorf("stackedHostProfile(%q) = (%q, %v), want (%q, %v)", tc.label, got, ok, tc.want, tc.ok)
		}
	}
}

func TestStackedCgroupsReadsOnlyNonUnconfinedStacks(t *testing.T) {
	proc := t.TempDir()
	write := func(pid, comm, label, cgroup string) {
		dir := filepath.Join(proc, pid)
		if err := os.MkdirAll(filepath.Join(dir, "attr/apparmor"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{
			"comm":                  comm,
			"attr/apparmor/current": label,
			"cgroup":                cgroup,
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("100", "transmission-da", stackedTransmission, "0::/kubepods-podAAAA.slice")
	write("101", "qbittorrent-nox", harmlessUnconfined, "0::/kubepods-podBBBB.slice")
	write("102", "catatonit", "cri-containerd.apparmor.d (enforce)", "0::/kubepods-podBBBB.slice")
	if err := os.MkdirAll(filepath.Join(proc, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := stackedCgroups(proc)
	if len(got) != 1 || got[0] != "0::/kubepods-podAAAA.slice" {
		t.Fatalf("stackedCgroups = %q, want only the transmission stack", got)
	}
}

// A stacked StatefulSet pod is deleted whether it is Ready or not, and the
// wait is for a Ready pod with a new UID, not for a StatefulSet rollout.
func TestRecreateStackedWorkloadsDeletesPodAndWaitsForNewUID(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ready bool
	}{
		{name: "unready", ready: false},
		{name: "ready", ready: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const (
				oldUID = "11111111-2222-3333-4444-555555555555"
				newUID = "22222222-3333-4444-5555-666666666666"
			)
			set := readyStatefulSet("transmission")
			set.Status.ReadyReplicas = 0
			set.Status.UpdatedReplicas = 0
			oldPod := appPod("transmission-0", "transmission", oldUID, "StatefulSet", "transmission")
			if tc.ready {
				readyPod(oldPod)
			} else {
				unreadyPod(oldPod)
			}
			replacement := readyPod(appPod("transmission-0", "transmission", newUID, "StatefulSet", "transmission"))
			cs := fake.NewSimpleClientset(set, oldPod)
			replaceOnDelete(cs, "transmission-0", types.UID(oldUID), replacement)
			apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
				[]string{"0::/kubepods-pod11111111_2222_3333_4444_555555555555.slice"},
				100*time.Millisecond, time.Millisecond)
			if err != nil {
				t.Fatalf("recreateStackedWorkloads: %v", err)
			}
			if len(apps) != 1 || apps[0] != "transmission" {
				t.Fatalf("recreated apps = %q, want [transmission]", apps)
			}
			got, err := cs.CoreV1().Pods("seedbox").Get(context.Background(), "transmission-0", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.UID != types.UID(newUID) {
				t.Errorf("pod UID = %s, want replacement %s", got.UID, newUID)
			}
			after, err := cs.AppsV1().StatefulSets("seedbox").Get(context.Background(), "transmission", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := after.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"]; got != "" {
				t.Errorf("StatefulSet was stamped (%q); deletion should be enough", got)
			}
		})
	}
}

// Until a Ready pod with a new UID exists, the wait does not succeed, and the
// StatefulSet's own ReadyReplicas status is not used as a shortcut.
func TestRecreateStackedWorkloadsWaitsForNewUID(t *testing.T) {
	const oldUID = "33333333-4444-5555-6666-777777777777"
	set := readyStatefulSet("transmission")
	oldPod := unreadyPod(appPod("transmission-0", "transmission", oldUID, "StatefulSet", "transmission"))
	cs := fake.NewSimpleClientset(set, oldPod)
	_, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{"0::/kubepods-pod33333333_4444_5555_6666_777777777777.slice"},
		30*time.Millisecond, 5*time.Millisecond)
	if err == nil {
		t.Fatal("recreateStackedWorkloads succeeded without a replacement pod")
	}
	for _, want := range []string{"the recreated workloads are not ready", "statefulset/transmission"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
	if _, err := cs.CoreV1().Pods("seedbox").Get(context.Background(), "transmission-0", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("old pod was not deleted: err = %v", err)
	}
}

// A Deployment pod is deleted through its ReplicaSet ownership and waited for
// by a Ready replacement pod with a new UID, without stamping the Deployment.
func TestRecreateStackedWorkloadsDeletesDeploymentPodThroughReplicaSet(t *testing.T) {
	const (
		oldUID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		newUID = "bbbbbbbb-cccc-dddd-eeee-ffffffffffff"
	)
	dep := readyDeployment("s5n-dashboard-api")
	dep.Status.ReadyReplicas = 0
	dep.Status.UpdatedReplicas = 0
	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "s5n-dashboard-api-abc", Namespace: "seedbox",
			OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "s5n-dashboard-api"}},
		},
	}
	oldPod := unreadyPod(appPod("s5n-dashboard-api-abc-x", "", oldUID, "ReplicaSet", "s5n-dashboard-api-abc"))
	replacement := readyPod(appPod("s5n-dashboard-api-abc-y", "", newUID, "ReplicaSet", "s5n-dashboard-api-abc"))
	cs := fake.NewSimpleClientset(dep, rs, oldPod)
	replaceOnDelete(cs, "s5n-dashboard-api-abc-x", types.UID(oldUID), replacement)
	apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{"0::/kubepods-podaaaaaaaa_bbbb_cccc_dddd_eeeeeeeeeeee.slice"},
		100*time.Millisecond, time.Millisecond)
	if err != nil {
		t.Fatalf("recreateStackedWorkloads: %v", err)
	}
	if len(apps) != 1 || apps[0] != "s5n-dashboard-api" {
		t.Fatalf("recreated apps = %q, want [s5n-dashboard-api]", apps)
	}
	if _, err := cs.CoreV1().Pods("seedbox").Get(context.Background(), "s5n-dashboard-api-abc-x", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("old Deployment pod was not deleted: err = %v", err)
	}
	got, err := cs.CoreV1().Pods("seedbox").Get(context.Background(), "s5n-dashboard-api-abc-y", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.UID != types.UID(newUID) {
		t.Errorf("replacement pod UID = %s, want %s", got.UID, newUID)
	}
	after, err := cs.AppsV1().Deployments("seedbox").Get(context.Background(), "s5n-dashboard-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"]; got != "" {
		t.Errorf("Deployment was stamped (%q); deletion should be enough", got)
	}
}

// The confinement restart recreates only the pod whose process carries a
// stacked host profile; qbittorrent's pod and workload are left alone.
func TestRecreateStackedWorkloadsIsTargeted(t *testing.T) {
	const (
		oldTxUID = "11111111-2222-3333-4444-555555555555"
		newTxUID = "22222222-3333-4444-5555-666666666666"
		qbtUID   = "66666666-7777-8888-9999-aaaaaaaaaaaa"
	)
	oldTx := unreadyPod(appPod("transmission-0", "transmission", oldTxUID, "StatefulSet", "transmission"))
	newTx := readyPod(appPod("transmission-0", "transmission", newTxUID, "StatefulSet", "transmission"))
	cs := fake.NewSimpleClientset(
		readyDeployment("s5n-dashboard-api"),
		readyStatefulSet("transmission"),
		readyStatefulSet("qbittorrent"),
		oldTx,
		appPod("qbittorrent-0", "qbittorrent", qbtUID, "StatefulSet", "qbittorrent"),
	)
	replaceOnDelete(cs, "transmission-0", types.UID(oldTxUID), newTx)
	apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{"0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod11111111_2222_3333_4444_555555555555.slice"},
		100*time.Millisecond, time.Millisecond)
	if err != nil {
		t.Fatalf("recreateStackedWorkloads: %v", err)
	}
	if len(apps) != 1 || apps[0] != "transmission" {
		t.Fatalf("recreated apps = %q, want [transmission]", apps)
	}
	gotTx, err := cs.CoreV1().Pods("seedbox").Get(context.Background(), "transmission-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if gotTx.UID != types.UID(newTxUID) {
		t.Errorf("transmission pod UID = %s, want %s", gotTx.UID, newTxUID)
	}
	gotQbt, err := cs.CoreV1().Pods("seedbox").Get(context.Background(), "qbittorrent-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if gotQbt.UID != types.UID(qbtUID) {
		t.Errorf("qbittorrent pod UID = %s, want untouched %s", gotQbt.UID, qbtUID)
	}
	for _, name := range []string{"transmission", "qbittorrent"} {
		set, err := cs.AppsV1().StatefulSets("seedbox").Get(context.Background(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(set.Spec.Template.Annotations) != 0 {
			t.Errorf("%s StatefulSet annotations = %v, want untouched", name, set.Spec.Template.Annotations)
		}
	}
}

// A harmless unconfined stack only: nothing to recreate and no pod deleted.
func TestRecreateStackedWorkloadsWithOnlyUnconfinedStacks(t *testing.T) {
	cs := fake.NewSimpleClientset(
		readyStatefulSet("qbittorrent"),
		appPod("qbittorrent-0", "qbittorrent", "66666666-7777-8888-9999-aaaaaaaaaaaa", "StatefulSet", "qbittorrent"),
	)
	apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox", nil, time.Second, time.Millisecond)
	if err != nil {
		t.Fatalf("recreateStackedWorkloads: %v", err)
	}
	if len(apps) != 0 {
		t.Fatalf("recreated apps = %q, want none", apps)
	}
	if _, err := cs.CoreV1().Pods("seedbox").Get(context.Background(), "qbittorrent-0", metav1.GetOptions{}); err != nil {
		t.Fatalf("qbittorrent pod was touched: %v", err)
	}
}

// A Job pod and a bare pod have no workload to recreate; they are skipped and
// not deleted.
func TestRecreateStackedWorkloadsSkipsJobAndBarePods(t *testing.T) {
	const (
		txUID   = "11111111-2222-3333-4444-555555555555"
		txNew   = "22222222-3333-4444-5555-666666666666"
		jobUID  = "33333333-4444-5555-6666-777777777777"
		bareUID = "44444444-5555-6666-7777-888888888888"
	)
	cgroup := func(uid string) string {
		return "0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod" + strings.ReplaceAll(uid, "-", "_") + ".slice"
	}
	oldTx := unreadyPod(appPod("transmission-0", "transmission", txUID, "StatefulSet", "transmission"))
	newTx := readyPod(appPod("transmission-0", "transmission", txNew, "StatefulSet", "transmission"))
	jobPod := appPod("wiring-abc", "wiring", jobUID, "Job", "wiring-abc")
	jobPod.Status.Phase = corev1.PodRunning
	barePod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: "seedbox", UID: types.UID(bareUID)},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	cs := fake.NewSimpleClientset(readyStatefulSet("transmission"), oldTx, jobPod, barePod)
	replaceOnDelete(cs, "transmission-0", types.UID(txUID), newTx)
	apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{cgroup(txUID), cgroup(jobUID), cgroup(bareUID)},
		100*time.Millisecond, time.Millisecond)
	if err != nil {
		t.Fatalf("recreateStackedWorkloads: %v", err)
	}
	if len(apps) != 1 || apps[0] != "transmission" {
		t.Fatalf("recreated apps = %q, want only [transmission]", apps)
	}
	for _, name := range []string{"wiring-abc", "bare"} {
		if _, err := cs.CoreV1().Pods("seedbox").Get(context.Background(), name, metav1.GetOptions{}); err != nil {
			t.Errorf("skipped pod %s was deleted: %v", name, err)
		}
	}
	set, err := cs.AppsV1().StatefulSets("seedbox").Get(context.Background(), "transmission", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Spec.Template.Annotations) != 0 {
		t.Errorf("transmission StatefulSet annotations = %v, want untouched", set.Spec.Template.Annotations)
	}
}

func TestRecreateStackedWorkloadsStillErrorsOnReplicaSetWithoutDeployment(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "orphan-abc", Namespace: "seedbox"}},
		appPod("orphan-abc-x", "orphan", "55555555-6666-7777-8888-999999999999", "ReplicaSet", "orphan-abc"),
	)
	_, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{"0::/kubepods-pod55555555_6666_7777_8888_999999999999.slice"},
		time.Second, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "no owning Deployment") {
		t.Fatalf("err = %v, want the ReplicaSet-without-Deployment error", err)
	}
}
