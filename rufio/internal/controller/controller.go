package controller

import (
	"context"
	"fmt"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/pkg/kubeapi"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
)

const (
	trueString = "true"

	// defaultBMCConnectTimeout is used when the caller leaves the BMC connect timeout unset.
	defaultBMCConnectTimeout = time.Minute
)

var schemeBuilder = runtime.NewSchemeBuilder(
	scheme.AddToScheme,
	// The deprecated bmc Machine and Task, which only exist in v1alpha1.
	bmc.AddToScheme,
	// Jobs.
	bmcv2.AddToScheme,
	// Hardware: its BMC connection, conditions and status.attributes.outOfBand.
	v1alpha2.AddToScheme,
)

// DefaultScheme returns a scheme with all the types necessary for the Rufio controller.
func DefaultScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = schemeBuilder.AddToScheme(s)
	return s
}

// Reconciler is a type for managing Workflows.
type Reconciler struct {
	client  client.Client
	nowFunc func() time.Time
	backoff *backoff.ExponentialBackOff
}

// disableConfigMapCache makes the manager's client read ConfigMaps straight from the API server.
// ConfigMaps are read rarely and one at a time (a Secure Boot certificate), and a cached read
// would need list and watch on every ConfigMap in the cluster and would block until the informer
// syncs, hanging the Task reconciler when that access isn't granted. A direct read only needs get
// on the referenced ConfigMap.
func disableConfigMapCache(opts *ctrl.Options) {
	if opts.Client.Cache == nil {
		opts.Client.Cache = &client.CacheOptions{}
	}
	opts.Client.Cache.DisableFor = append(opts.Client.Cache.DisableFor, &corev1.ConfigMap{})
}

func NewManager(cfg *rest.Config, opts ctrl.Options, bmcConnectTimeout, powerCheckInterval, inventoryRefreshInterval time.Duration, inventoryCollectionEnabled bool, maxConcurrentReconciles int, tls TLSVerification) (ctrl.Manager, error) {
	if opts.Scheme == nil {
		opts.Scheme = DefaultScheme()
	}

	if bmcConnectTimeout <= 0 {
		bmcConnectTimeout = defaultBMCConnectTimeout
	}

	disableConfigMapCache(&opts)

	mgr, err := ctrl.NewManager(cfg, opts)
	if err != nil {
		return nil, fmt.Errorf("controller manager: %w", err)
	}

	ctrlOpts := ctrlcontroller.Options{MaxConcurrentReconciles: maxConcurrentReconciles}
	if err := NewReconciler(mgr.GetClient()).SetupWithManager(context.Background(), mgr, NewClientFunc(bmcConnectTimeout, tls), powerCheckInterval, inventoryRefreshInterval, inventoryCollectionEnabled, ctrlOpts); err != nil {
		return nil, fmt.Errorf("unable to create reconciler: %w", err)
	}

	return mgr, nil
}

// TODO(jacobweinstock): add functional arguments to the signature.
// TODO(jacobweinstock): write functional argument for customizing the backoff.
func NewReconciler(c client.Client) *Reconciler {
	bo := backoff.NewExponentialBackOff()
	bo.MaxInterval = 5 * time.Second
	return &Reconciler{
		client:  c,
		nowFunc: time.Now,
		backoff: bo,
	}
}

// SetupWithManager sets up the Rufio controllers with the Manager:
//   - Jobs, which run BMC operations;
//   - the deprecated bmc Tasks, translated into the Jobs that run their actions;
//   - the deprecated bmc Machines, polled for their power state and inventory;
//   - Hardware with a BMC connection of its own, polled the same way;
//   - the translation of bmc Machines into the Hardware that refers to them.
//
// The controllers of the deprecated kinds only run while their CRDs exist.
func (r *Reconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager, bmcClient ClientFunc, powerCheckInterval, inventoryRefreshInterval time.Duration, inventoryCollectionEnabled bool, opts ctrlcontroller.Options) error {
	indexer := mgr.GetFieldIndexer()
	if err := indexer.IndexField(ctx, &v1alpha2.Hardware{}, hardwareBMCRefIndexKey, hardwareBMCRefIndexFunc); err != nil {
		return fmt.Errorf("unable to index Hardware by bmcRef: %w", err)
	}
	if err := indexer.IndexField(ctx, &v1alpha2.Hardware{}, hardwareMachineIndexKey, hardwareMachineIndexFunc); err != nil {
		return fmt.Errorf("unable to index Hardware by translated Machine: %w", err)
	}

	if err := indexer.IndexField(ctx, &v1alpha2.Hardware{}, hardwareSecretIndexKey, hardwareSecretIndexFunc); err != nil {
		return fmt.Errorf("unable to index Hardware by Secret: %w", err)
	}
	if err := indexer.IndexField(ctx, &bmcv2.Job{}, jobSecretIndexKey, jobSecretIndexFunc); err != nil {
		return fmt.Errorf("unable to index Jobs by Secret: %w", err)
	}

	if err := indexer.IndexField(ctx, &bmcv2.Job{}, jobTargetIndexKey, jobTargetIndexFunc); err != nil {
		return fmt.Errorf("unable to index Jobs by BMC: %w", err)
	}
	if err := indexer.IndexField(ctx, &v1alpha2.Hardware{}, hardwareBMCHostIndexKey, hardwareBMCHostIndexFunc); err != nil {
		return fmt.Errorf("unable to index Hardware by BMC host: %w", err)
	}

	machines, err := kubeapi.Served(mgr.GetClient(), &bmc.Machine{})
	if err != nil {
		return fmt.Errorf("checking whether bmc Machines are served: %w", err)
	}
	tasks, err := kubeapi.Served(mgr.GetClient(), &bmc.Task{})
	if err != nil {
		return fmt.Errorf("checking whether bmc Tasks are served: %w", err)
	}

	if machines {
		if err := indexer.IndexField(ctx, &bmc.Machine{}, machineSecretIndexKey, machineSecretIndexFunc); err != nil {
			return fmt.Errorf("unable to index Machines by Secret: %w", err)
		}
		if err := NewMachineReconciler(mgr.GetClient(), mgr.GetEventRecorder("machine-controller"), bmcClient, powerCheckInterval, inventoryRefreshInterval, inventoryCollectionEnabled).SetupWithManager(ctx, mgr, opts); err != nil {
			return fmt.Errorf("unable to create Machines controller: %w", err)
		}
	}

	hardware := NewHardwareReconciler(mgr.GetClient(), mgr.GetEventRecorder("hardware-controller"), bmcClient, powerCheckInterval, inventoryRefreshInterval, inventoryCollectionEnabled)
	hardware.machines = machines
	if err := hardware.SetupWithManager(mgr, opts); err != nil {
		return fmt.Errorf("unable to create Hardware controller: %w", err)
	}

	if machines {
		if err := NewMachineTranslationReconciler(mgr.GetClient()).SetupWithManager(mgr, opts); err != nil {
			return fmt.Errorf("unable to create Machine translation controller: %w", err)
		}
	}

	jobs := NewJobReconciler(mgr.GetClient(), mgr.GetAPIReader(), bmcClient).WithEventRecorder(mgr.GetEventRecorder("job-controller"))
	jobs.tasks = tasks
	jobs.machines = machines
	if err := jobs.SetupWithManager(ctx, mgr, opts); err != nil {
		return fmt.Errorf("unable to create Jobs controller: %w", err)
	}

	if tasks {
		if err := NewTaskReconciler(mgr.GetClient(), bmcClient).SetupWithManager(mgr, opts); err != nil {
			return fmt.Errorf("unable to create Tasks controller: %w", err)
		}
	}

	return nil
}
