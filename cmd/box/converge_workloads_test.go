package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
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

// The confinement restart recreates only the workload whose pod carries a
// stacked host profile; qbittorrent's pod and workload are left alone.
func TestRecreateStackedWorkloadsIsTargeted(t *testing.T) {
	cs := fake.NewSimpleClientset(
		readyDeployment("s5n-dashboard-api"),
		readyStatefulSet("transmission"),
		readyStatefulSet("qbittorrent"),
		appPod("transmission-0", "transmission", "11111111-2222-3333-4444-555555555555", "StatefulSet", "transmission"),
		appPod("qbittorrent-0", "qbittorrent", "66666666-7777-8888-9999-aaaaaaaaaaaa", "StatefulSet", "qbittorrent"),
	)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{"0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod11111111_2222_3333_4444_555555555555.slice"},
		now, time.Second, time.Millisecond)
	if err != nil {
		t.Fatalf("recreateStackedWorkloads: %v", err)
	}
	if len(apps) != 1 || apps[0] != "transmission" {
		t.Fatalf("recreated apps = %q, want [transmission]", apps)
	}
	sets, err := cs.AppsV1().StatefulSets("seedbox").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range sets.Items {
		got := sets.Items[i].Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"]
		switch sets.Items[i].Name {
		case "transmission":
			if got != "2026-12-18T12:00:00Z" {
				t.Errorf("transmission restartedAt = %q, want the stamp", got)
			}
		case "qbittorrent":
			if got != "" {
				t.Errorf("qbittorrent was restarted (%q) although its pods were not stacked", got)
			}
		}
	}
	deps, err := cs.AppsV1().Deployments("seedbox").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := deps.Items[0].Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"]; got != "" {
		t.Errorf("dashboard Deployment was restarted (%q) although nothing was stacked there", got)
	}
}

// A timely harmless unconfined stack only: nothing to recreate, no stamp.
func TestRecreateStackedWorkloadsWithOnlyUnconfinedStacks(t *testing.T) {
	cs := fake.NewSimpleClientset(
		readyStatefulSet("qbittorrent"),
		appPod("qbittorrent-0", "qbittorrent", "66666666-7777-8888-9999-aaaaaaaaaaaa", "StatefulSet", "qbittorrent"),
	)
	// stackedCgroups already filters out non-unconfined stacks; an empty
	// offending list must not touch the qbittorrent workload.
	apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox", nil, time.Now(), time.Second, time.Millisecond)
	if err != nil {
		t.Fatalf("recreateStackedWorkloads: %v", err)
	}
	if len(apps) != 0 {
		t.Fatalf("recreated apps = %q, want none", apps)
	}
	set, err := cs.AppsV1().StatefulSets("seedbox").Get(context.Background(), "qbittorrent", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Spec.Template.Annotations) != 0 {
		t.Errorf("qbittorrent annotations = %v, want untouched", set.Spec.Template.Annotations)
	}
}

func TestRecreateStackedWorkloadsFollowsReplicaSetToDeployment(t *testing.T) {
	cs := fake.NewSimpleClientset(
		readyDeployment("s5n-dashboard-api"),
		&appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name: "s5n-dashboard-api-abc", Namespace: "seedbox",
				OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "s5n-dashboard-api"}},
			},
		},
		appPod("s5n-dashboard-api-abc-x", "", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "ReplicaSet", "s5n-dashboard-api-abc"),
	)
	apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{"0::/kubepods-podaaaaaaaa_bbbb_cccc_dddd_eeeeeeeeeeee.slice"},
		time.Now(), time.Second, time.Millisecond)
	if err != nil {
		t.Fatalf("recreateStackedWorkloads: %v", err)
	}
	if len(apps) != 1 || apps[0] != "s5n-dashboard-api" {
		t.Fatalf("recreated apps = %q, want dashboard deployment", apps)
	}
	d, err := cs.AppsV1().Deployments("seedbox").Get(context.Background(), "s5n-dashboard-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] == "" {
		t.Error("dashboard Deployment was not stamped through its ReplicaSet owner")
	}
}

func TestRecreateStackedWorkloadsSkipsJobAndBarePods(t *testing.T) {
	const (
		txUID   = "11111111-2222-3333-4444-555555555555"
		jobUID  = "22222222-3333-4444-5555-666666666666"
		bareUID = "33333333-4444-5555-6666-777777777777"
	)
	cgroup := func(uid string) string {
		return "0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod" + strings.ReplaceAll(uid, "-", "_") + ".slice"
	}
	cs := fake.NewSimpleClientset(
		readyStatefulSet("transmission"),
		appPod("transmission-0", "transmission", txUID, "StatefulSet", "transmission"),
		appPod("wiring-abc", "wiring", jobUID, "Job", "wiring-abc"),
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: "seedbox", UID: types.UID(bareUID)}},
	)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	apps, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{cgroup(txUID), cgroup(jobUID), cgroup(bareUID)}, now, time.Second, time.Millisecond)
	if err != nil {
		t.Fatalf("recreateStackedWorkloads: %v", err)
	}
	if len(apps) != 1 || apps[0] != "transmission" {
		t.Fatalf("recreated apps = %q, want only [transmission]", apps)
	}
	set, err := cs.AppsV1().StatefulSets("seedbox").Get(context.Background(), "transmission", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"]; got != "2026-12-18T12:00:00Z" {
		t.Errorf("transmission restartedAt = %q, want the stamp", got)
	}
}

func TestRecreateStackedWorkloadsStillErrorsOnReplicaSetWithoutDeployment(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "orphan-abc", Namespace: "seedbox"}},
		appPod("orphan-abc-x", "orphan", "44444444-5555-6666-7777-888888888888", "ReplicaSet", "orphan-abc"),
	)
	_, err := recreateStackedWorkloads(context.Background(), cs, "seedbox",
		[]string{"0::/kubepods-pod44444444_5555_6666_7777_888888888888.slice"},
		time.Now(), time.Second, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "no owning Deployment") {
		t.Fatalf("err = %v, want the ReplicaSet-without-Deployment error", err)
	}
}

func TestSelectedWorkloadsRolledOutFailsWhenNotReady(t *testing.T) {
	set := readyStatefulSet("transmission")
	set.Status.ReadyReplicas = 0
	cs := fake.NewSimpleClientset(set)
	ready, not, err := selectedWorkloadsRolledOut(context.Background(), cs, "seedbox", nil, []string{"transmission"})
	if err != nil {
		t.Fatal(err)
	}
	if ready || len(not) != 1 || not[0] != "statefulset/transmission" {
		t.Fatalf("selectedWorkloadsRolledOut = (%v, %q, %v), want not ready statefulset/transmission", ready, not, err)
	}
	if !strings.Contains(stackedTransmission, "transmission-daemon") {
		t.Fatal("test constant lost its profile name")
	}
}
