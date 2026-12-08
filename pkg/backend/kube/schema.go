package kube

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// crdGVK is the kind of a CustomResourceDefinition. Only its metadata is read.
var crdGVK = schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"}

const (
	// annotationStorageSchema marks a CRD whose stored objects all have upstream's v1alpha2 shape. The
	// startup migration (package crd) sets it, as the last step.
	annotationStorageSchema = "tinkerbell.org/storage-schema"
	storageSchemaCurrent    = "2"
)

// storageSchemaCRDs are the CRDs of the kinds the Tink server reads: Workflows, Hardware and Policies.
var storageSchemaCRDs = []string{
	"workflows.tinkerbell.org",
	"hardware.tinkerbell.org",
	"policies.tinkerbell.org",
}

// StorageSchemaCurrent reports whether the shape migration has completed for the kinds the Tink server
// reads: their CRDs carry the annotation tinkerbell.org/storage-schema "2". Until then the stored objects
// may still have the earlier shape. A CRD that is not installed is not current. The CRDs are read from the
// API server, not from a cache.
func (b *Backend) StorageSchemaCurrent(ctx context.Context) (bool, error) {
	for _, name := range storageSchemaCRDs {
		crd := &metav1.PartialObjectMetadata{}
		crd.SetGroupVersionKind(crdGVK)
		err := b.cluster.GetAPIReader().Get(ctx, types.NamespacedName{Name: name}, crd)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("failed to get CRD %s: %w", name, err)
		}
		if crd.Annotations[annotationStorageSchema] != storageSchemaCurrent {
			return false, nil
		}
	}

	return true, nil
}
