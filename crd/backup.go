package crd

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// LabelMigrationBackup is the label key of the Secrets the migration writes to hold the objects as they were
// stored before it. Caches that read other Secrets leave these out: each holds one object's full JSON.
const LabelMigrationBackup = "tinkerbell.org/migration-backup"

// SkipBackupSecrets makes the cache of o leave out the Secrets that hold migration backups. A manager that
// caches Secrets (Rufio and the Kubernetes backend read BMC credentials through one) would otherwise keep one
// full JSON copy of every migrated object in memory until the backups are deleted. The namespaces of
// o.DefaultNamespaces apply to the Secret informer as to any other.
func SkipBackupSecrets(o *cache.Options) {
	notBackup, err := labels.NewRequirement(LabelMigrationBackup, selection.DoesNotExist, nil)
	if err != nil {
		panic(err) // a constant key and operator cannot be invalid
	}
	if o.ByObject == nil {
		o.ByObject = map[client.Object]cache.ByObject{}
	}
	o.ByObject[&corev1.Secret{}] = cache.ByObject{Label: labels.NewSelector().Add(*notBackup)}
}

const (
	// labelBackup marks the Secrets that hold the objects as they were stored before the migration.
	labelBackup = LabelMigrationBackup
	// annotationBackupOf says which resource and object a backup Secret holds, in one line for a person.
	annotationBackupOf = "tinkerbell.org/migration-backup-of"

	// The backups live in Tinkerbell's namespace, not the object's, so each says where its object is. What a
	// label value can hold (a kind, a group, a namespace) is a label, to select with; the rest is annotations.
	labelBackupKind            = "tinkerbell.org/migration-backup-kind"
	labelBackupGroup           = "tinkerbell.org/migration-backup-group"
	labelBackupSourceNS        = "tinkerbell.org/migration-backup-source-namespace"
	annotationBackupSourceNS   = "tinkerbell.org/migration-backup-source-namespace"
	annotationBackupSourceName = "tinkerbell.org/migration-backup-source-name"
	annotationBackupAPIVersion = "tinkerbell.org/migration-backup-source-api-version"
	annotationBackupKind       = "tinkerbell.org/migration-backup-source-kind"
	annotationBackupUID        = "tinkerbell.org/migration-backup-source-uid"

	backupKeyJSON = "object.json"
	backupKeyGzip = "object.json.gz"
	// backupLimit is what a backup may hold: a Secret is limited to 1 MiB, and some of it is metadata.
	backupLimit = 900 * 1024
)

var secretsGVR = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}

func backupName(uid types.UID) string { return "tinkerbell-migration-backup-" + string(uid) }

// encodeBackup returns the Secret key and bytes that hold the stored JSON of obj: the JSON itself, or when it
// is too large for a Secret, gzip compressed. An object that does not fit even then cannot be backed up.
func encodeBackup(obj *unstructured.Unstructured) (key string, data []byte, err error) {
	raw, err := json.Marshal(obj.Object)
	if err != nil {
		return "", nil, err
	}
	if len(raw) <= backupLimit {
		return backupKeyJSON, raw, nil
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return "", nil, err
	}
	if err := zw.Close(); err != nil {
		return "", nil, err
	}
	if buf.Len() > backupLimit {
		return "", nil, fmt.Errorf("its stored JSON is %d bytes (%d compressed), more than the %d a backup Secret can hold", len(raw), buf.Len(), backupLimit)
	}
	return backupKeyGzip, buf.Bytes(), nil
}

// backupNS returns the namespace of the backups, or an error when none is configured. A backup never falls back
// to the namespace of its object: nothing grants Secret writes there.
func (t Tinkerbell) backupNS() (string, error) {
	if t.backupNamespace == "" {
		return "", errors.New("no backup namespace is set: the migration keeps its backups in Tinkerbell's own namespace only, " +
			"which Tinkerbell learns from the pod it runs in (see WithBackupNamespace)")
	}
	return t.backupNamespace, nil
}

// backup writes the Secret that holds obj as stored, in the backup namespace. Its labels and annotations name
// the object's namespace, name, API version, kind and UID, which is what a restore needs.
// An existing backup is replaced by the current object unless keep is set: a half migrated object is no longer what was stored, and its backup must stay.
func (t Tinkerbell) backup(ctx context.Context, gvr schema.GroupVersionResource, obj *unstructured.Unstructured, keep bool) error {
	ns, err := t.backupNS()
	if err != nil {
		return err
	}
	key, data, err := encodeBackup(obj)
	if err != nil {
		return err
	}
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{
			"name": backupName(obj.GetUID()), "namespace": ns,
			"labels": map[string]any{
				labelBackup:         "2",
				labelBackupKind:     obj.GetKind(),
				labelBackupGroup:    gvr.Group,
				labelBackupSourceNS: obj.GetNamespace(),
			},
			"annotations": map[string]any{
				annotationBackupOf:         fmt.Sprintf("%s.%s %s/%s", gvr.Resource, gvr.Group, obj.GetNamespace(), obj.GetName()),
				annotationBackupSourceNS:   obj.GetNamespace(),
				annotationBackupSourceName: obj.GetName(),
				annotationBackupAPIVersion: obj.GetAPIVersion(),
				annotationBackupKind:       obj.GetKind(),
				annotationBackupUID:        string(obj.GetUID()),
			},
		},
		"type": "Opaque",
		"data": map[string]any{key: base64.StdEncoding.EncodeToString(data)},
	}}
	res := t.Dynamic.Resource(secretsGVR).Namespace(ns)
	_, err = res.Create(ctx, secret, metav1.CreateOptions{FieldManager: migrationFieldManager})
	if !isAlreadyExists(err) {
		return err
	}
	if keep {
		return nil
	}
	cur, err := res.Get(ctx, secret.GetName(), metav1.GetOptions{})
	if err != nil {
		return err
	}
	have, _, _ := unstructured.NestedStringMap(cur.Object, "data")
	if len(have) == 1 && have[key] == base64.StdEncoding.EncodeToString(data) {
		return nil
	}
	secret.SetResourceVersion(cur.GetResourceVersion())
	_, err = res.Update(ctx, secret, metav1.UpdateOptions{FieldManager: migrationFieldManager})
	return err
}

// readBackup returns the object as it was stored before its migration started, from the backup namespace.
func (t Tinkerbell) readBackup(ctx context.Context, cur *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	ns, err := t.backupNS()
	if err != nil {
		return nil, fmt.Errorf("its migration was interrupted and its backup cannot be read: %w", err)
	}
	s, err := t.Dynamic.Resource(secretsGVR).Namespace(ns).Get(ctx, backupName(cur.GetUID()), metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("its migration was interrupted and its backup cannot be read: %w", err)
	}
	for _, key := range []string{backupKeyJSON, backupKeyGzip} {
		enc, found, _ := unstructured.NestedString(s.Object, "data", key)
		if !found {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			return nil, err
		}
		if key == backupKeyGzip {
			zr, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				return nil, err
			}
			if raw, err = io.ReadAll(zr); err != nil {
				return nil, err
			}
		}
		out := &unstructured.Unstructured{}
		if err := out.UnmarshalJSON(raw); err != nil {
			return nil, err
		}
		return out, nil
	}
	return nil, fmt.Errorf("the backup Secret %s holds no object", s.GetName())
}
