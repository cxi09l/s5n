package configmap

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/swizzin/s5n/internal/attention"
)

func at(minute int) time.Time {
	return time.Date(2026, 12, 12, 3, minute, 0, 0, time.UTC)
}

func one() []attention.Notice {
	return []attention.Notice{{ID: "stopped", Event: "stopped", Text: "s5n 0.5.1 → 0.5.2 stopped", Since: at(0)}}
}

func writer(t *testing.T, cs *fake.Clientset) Writer {
	t.Helper()
	return Writer{Client: cs, Namespace: "seedbox", Name: "s5n-attention"}
}

func TestSaveCreatesTheRecordAndLoadReadsIt(t *testing.T) {
	cs := fake.NewClientset()
	w := writer(t, cs)
	if err := w.Save(context.Background(), one()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	cm, err := cs.CoreV1().ConfigMaps("seedbox").Get(context.Background(), "s5n-attention", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("the record was not created: %v", err)
	}
	if got := cm.Labels["app.kubernetes.io/managed-by"]; got != "box" {
		t.Errorf("managed-by = %q, want box", got)
	}
	if got := cm.Labels["app.kubernetes.io/part-of"]; got != "s5n" {
		t.Errorf("part-of = %q, want s5n", got)
	}
	if _, ok := cm.Data[Key]; !ok {
		t.Fatalf("the record has no %s: %v", Key, cm.Data)
	}
	got, err := w.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got) != 1 || got[0] != one()[0] {
		t.Errorf("Load = %+v, want %+v", got, one())
	}
}

func TestLoadOfARecordThatIsNotThereIsEmpty(t *testing.T) {
	got, err := writer(t, fake.NewClientset()).Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Load = %+v, want nothing", got)
	}
}

// The record is written only when it changed: a second save of the same set is
// no API write at all.
func TestSaveWritesOnlyAChange(t *testing.T) {
	cs := fake.NewClientset()
	w := writer(t, cs)
	if err := w.Save(context.Background(), one()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	updates := 0
	cs.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		updates++
		return false, nil, nil
	})
	if err := w.Save(context.Background(), one()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if updates != 0 {
		t.Errorf("an unchanged record wrote %d updates, want none", updates)
	}
	if err := w.Save(context.Background(), nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if updates != 1 {
		t.Errorf("emptying the record wrote %d updates, want one", updates)
	}
}

// A record a person edited has no resourceVersion conflict, but another writer
// may: the save reads again and writes.
func TestSaveRetriesAConflict(t *testing.T) {
	cs := fake.NewClientset()
	w := writer(t, cs)
	if err := w.Save(context.Background(), one()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	conflicts := 0
	cs.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		if conflicts == 0 {
			conflicts++
			return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, "s5n-attention", nil)
		}
		return false, nil, nil
	})
	if err := w.Save(context.Background(), nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if conflicts != 1 {
		t.Errorf("the save saw %d conflicts, want one", conflicts)
	}
	got, err := w.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("the record holds %+v after the retry, want nothing", got)
	}
}

// Two boxes' first writes meet at the create: the one that lost reads and
// writes.
func TestSaveRetriesACreateThatSomebodyElseWon(t *testing.T) {
	cs := fake.NewClientset()
	w := writer(t, cs)
	created := 0
	cs.PrependReactor("create", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		if created == 0 {
			created++
			return true, nil, apierrors.NewAlreadyExists(schema.GroupResource{Resource: "configmaps"}, "s5n-attention")
		}
		return false, nil, nil
	})
	if err := w.Save(context.Background(), one()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if created != 1 {
		t.Errorf("the save created %d times, want a create and a retry", created+1)
	}
}

// One bad entry is dropped and the rest is served: the API logs the line, and
// the record is not lost whole.
func TestLoadDropsWhatItCannotRead(t *testing.T) {
	cs := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "s5n-attention", Namespace: "seedbox"},
		Data:       map[string]string{Key: `[{"id":"stopped","event":"stopped","text":"s5n stopped","since":"2026-12-12T03:00:00Z"},{"id":"x"}]`},
	})
	got, err := writer(t, cs).Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got) != 1 || got[0].ID != "stopped" {
		t.Errorf("Load = %+v, want the one notice it could read", got)
	}
}

func TestAnEmptyRecordIsAListNotADeletion(t *testing.T) {
	cs := fake.NewClientset()
	w := writer(t, cs)
	if err := w.Save(context.Background(), nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	cm, err := cs.CoreV1().ConfigMaps("seedbox").Get(context.Background(), "s5n-attention", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("an empty record deleted the ConfigMap: %v", err)
	}
	if got := strings.TrimSpace(cm.Data[Key]); got != "[]" {
		t.Errorf("an empty record says %q, want a list with nothing in it", got)
	}
}
