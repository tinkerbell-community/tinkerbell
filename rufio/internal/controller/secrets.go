package controller

import (
	"context"
	"reflect"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// The controllers that open a BMC session read the credentials (and, for the RPC provider, the
// HMAC secrets) from Secrets their object refers to. They watch those Secrets, so a changed
// credential is used at once instead of at the next poll. These field indexes find the objects
// that refer to a Secret; their values are "namespace/name" of the Secret.
//
//nolint:gosec // field index names, not credentials.
const (
	hardwareSecretIndexKey = ".spec.bmc.connection.secrets"
	machineSecretIndexKey  = ".spec.connection.secrets"
	jobSecretIndexKey      = ".spec.connection.secrets"
)

// secretChanged filters Secret events to those that can change what a BMC session uses:
// a Secret appearing (it may have been missing) and a change of its data. Deletions are not
// acted on: the next BMC session fails for the missing Secret anyway.
var secretChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		older, ok := e.ObjectOld.(*corev1.Secret)
		if !ok {
			return false
		}
		newer, ok := e.ObjectNew.(*corev1.Secret)
		if !ok {
			return false
		}
		return !reflect.DeepEqual(older.Data, newer.Data)
	},
	DeleteFunc: func(event.DeleteEvent) bool { return false },
}

// connectionSecrets returns the Secrets conn, which belongs to an object in namespace, refers to,
// as index values. A v1alpha2 connection refers to Secrets in the namespace of the object that holds it.
func connectionSecrets(conn *bmc.Connection, namespace string) []string {
	if conn == nil {
		return nil
	}
	var out []string
	if ref := conn.CredentialsSecretRef; ref != nil && ref.Name != "" {
		out = append(out, secretIndexValue(namespace, ref.Name))
	}
	if po := conn.ProviderOptions; po != nil && po.RPC != nil && po.RPC.HMAC != nil {
		for _, refs := range po.RPC.HMAC.SecretRefs {
			for _, ref := range refs {
				out = append(out, secretIndexValue(namespace, ref.Name))
			}
		}
	}
	return out
}

func secretIndexValue(namespace, name string) string {
	return types.NamespacedName{Namespace: namespace, Name: name}.String()
}

// hardwareSecretIndexFunc is the IndexerFunc for hardwareSecretIndexKey.
func hardwareSecretIndexFunc(obj client.Object) []string {
	hw, ok := obj.(*v1alpha2.Hardware)
	if !ok || !hasBMCConnection(hw) {
		return nil
	}
	return connectionSecrets(&hw.Spec.BMC.Connection, hw.Namespace)
}

// machineSecretIndexFunc is the IndexerFunc for machineSecretIndexKey.
func machineSecretIndexFunc(obj client.Object) []string {
	m, ok := obj.(*bmcv1.Machine)
	if !ok {
		return nil
	}
	conn, err := conversion.MachineConnectionToV1Alpha2InNamespace(m.Spec.Connection, m.Namespace)
	if err != nil {
		return nil
	}
	return connectionSecrets(conn, m.Namespace)
}

// jobSecretIndexFunc is the IndexerFunc for jobSecretIndexKey. Only a Job with a connection of
// its own is indexed: one that finds its BMC through a Hardware or Machine resolves the
// Secret on each reconcile and is retried with backoff until it can.
func jobSecretIndexFunc(obj client.Object) []string {
	job, ok := obj.(*bmc.Job)
	if !ok {
		return nil
	}
	return connectionSecrets(job.Spec.Connection, job.Namespace)
}

// secretRequests lists the objects of list that refer to secret through index.
func secretRequests(ctx context.Context, c client.Client, secret client.Object, index string, list client.ObjectList, keep func(client.Object) bool) []reconcile.Request {
	if err := c.List(ctx, list, client.MatchingFields{index: secretIndexValue(secret.GetNamespace(), secret.GetName())}); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "listing the objects that refer to a Secret", "secret", client.ObjectKeyFromObject(secret), "index", index)
		return nil
	}
	var reqs []reconcile.Request
	_ = meta.EachListItem(list, func(o runtime.Object) error {
		obj, ok := o.(client.Object)
		if ok && (keep == nil || keep(obj)) {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
		}
		return nil
	})
	return reqs
}

// hardwareForSecret maps a Secret to the Hardware whose BMC connection refers to it.
func hardwareForSecret(c client.Client) handler.MapFunc {
	return func(ctx context.Context, secret client.Object) []reconcile.Request {
		return secretRequests(ctx, c, secret, hardwareSecretIndexKey, &v1alpha2.HardwareList{}, nil)
	}
}

// machineForSecret maps a Secret to the bmc Machines whose connection refers to it.
func machineForSecret(c client.Client) handler.MapFunc {
	return func(ctx context.Context, secret client.Object) []reconcile.Request {
		return secretRequests(ctx, c, secret, machineSecretIndexKey, &bmcv1.MachineList{}, nil)
	}
}

// jobForSecret maps a Secret to the Jobs that are not finished and whose connection refers to it.
func jobForSecret(c client.Client) handler.MapFunc {
	return func(ctx context.Context, secret client.Object) []reconcile.Request {
		return secretRequests(ctx, c, secret, jobSecretIndexKey, &bmc.JobList{}, func(o client.Object) bool {
			job, ok := o.(*bmc.Job)
			return ok &&
				!bmc.HasConditionStatus(job.Status.Conditions, bmc.ConditionTypeCompleted, bmc.ConditionStatusTrue) &&
				!bmc.HasConditionStatus(job.Status.Conditions, bmc.ConditionTypeFailed, bmc.ConditionStatusTrue)
		})
	}
}
