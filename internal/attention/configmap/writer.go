// Package configmap is box's writer for the attention record: the ConfigMap the
// dashboard's API mounts, in the seedbox's own namespace. box owns the object, so
// Helm never renders it and never prunes it.
//
// A write is a read, an update and a retry: the record is small, box is the only
// writer, and a conflict is another run that got there first.
package configmap

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/swizzin/s5n/internal/attention"
)

// Key is the record's one key: the open notices, oldest first.
const Key = "notices.json"

// DefaultTimeout bounds one write, and the reads a retry needs: the record is
// the telling, and the command that posted it is the work.
const DefaultTimeout = 10 * time.Second

// writeAttempts is how many times a conflict is re-read before the write is
// given up on. The caller warns, and the next wake tries again.
const writeAttempts = 3

// Writer is one box's record on its cluster.
type Writer struct {
	Client    kubernetes.Interface
	Namespace string
	// Name is the ConfigMap's name: the release's, with -attention.
	Name string
	// Timeout bounds one Save; zero is DefaultTimeout.
	Timeout time.Duration
}

func (w Writer) timeout() time.Duration {
	if w.Timeout > 0 {
		return w.Timeout
	}
	return DefaultTimeout
}

// Load is the open notices. A ConfigMap that is not there is an empty record:
// box creates it with the first condition, and a box that has none has none.
func (w Writer) Load(ctx context.Context) ([]attention.Notice, error) {
	if w.Client == nil {
		return nil, errors.New("attention: no cluster client")
	}
	ctx, cancel := context.WithTimeout(ctx, w.timeout())
	defer cancel()
	cm, err := w.Client.CoreV1().ConfigMaps(w.Namespace).Get(ctx, w.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the attention record %s: %w", w.Name, err)
	}
	// An entry box cannot read is dropped rather than refused: the condition it
	// recorded is gone from this run's view, and the next write repairs the file.
	notices, _ := attention.Parse([]byte(cm.Data[Key]))
	return notices, nil
}

// Save writes the whole list, creating the ConfigMap when it is absent and
// leaving it with an empty list when the last condition clears: the API's mount
// is the object, and deleting it would take the mount away until the kubelet
// projects it again.
func (w Writer) Save(ctx context.Context, notices []attention.Notice) error {
	if w.Client == nil {
		return errors.New("attention: no cluster client")
	}
	ctx, cancel := context.WithTimeout(ctx, w.timeout())
	defer cancel()
	data, err := attention.Encode(notices)
	if err != nil {
		return err
	}
	var last error
	for attempt := 0; attempt < writeAttempts; attempt++ {
		cm, err := w.Client.CoreV1().ConfigMaps(w.Namespace).Get(ctx, w.Name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			if _, err := w.Client.CoreV1().ConfigMaps(w.Namespace).Create(ctx, w.object(data), metav1.CreateOptions{}); err == nil {
				return nil
			} else if apierrors.IsAlreadyExists(err) {
				last = err
				continue
			} else {
				return fmt.Errorf("creating the attention record %s: %w", w.Name, err)
			}
		case err != nil:
			return fmt.Errorf("reading the attention record %s: %w", w.Name, err)
		}
		if cm.Data[Key] == string(data) && w.labelled(cm) {
			return nil
		}
		next := cm.DeepCopy()
		if next.Data == nil {
			next.Data = make(map[string]string, 1)
		}
		next.Data[Key] = string(data)
		next.Labels = labels()
		if _, err := w.Client.CoreV1().ConfigMaps(w.Namespace).Update(ctx, next, metav1.UpdateOptions{}); err == nil {
			return nil
		} else if apierrors.IsConflict(err) {
			last = err
			continue
		} else {
			return fmt.Errorf("writing the attention record %s: %w", w.Name, err)
		}
	}
	return fmt.Errorf("writing the attention record %s: %w", w.Name, last)
}

// object is the record a first write creates.
func (w Writer) object(data []byte) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      w.Name,
			Namespace: w.Namespace,
			Labels:    labels(),
		},
		Data: map[string]string{Key: string(data)},
	}
}

// labelled reports whether a record box reads carries box's labels: a hand
// edit that removed them is written back with the record.
func (w Writer) labelled(cm *corev1.ConfigMap) bool {
	for k, v := range labels() {
		if cm.Labels[k] != v {
			return false
		}
	}
	return true
}

// labels are what says the object is box's. The release's app.kubernetes.io
// labels are not: the record outlives a release and is never a chart object.
func labels() map[string]string {
	return map[string]string{
		"app.kubernetes.io/managed-by": "box",
		"app.kubernetes.io/part-of":    "s5n",
	}
}
