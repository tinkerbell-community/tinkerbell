package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/avast/retry-go/v4"
	bmclib "github.com/bmc-toolbox/bmclib/v2"
	"github.com/go-logr/logr"
	"github.com/tinkerbell/tinkerbell/api/conversion"
	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// HardwareReconciler reports on the BMC of v1alpha2 Hardware, in the Hardware's
// status: whether the BMC can be reached (condition Contactable), the power
// state (condition PowerState) and the out-of-band inventory
// (status.attributes.outOfBand). It does not change the state of the machine.
//
// It polls the BMC of Hardware that has a BMC connection of its own, like the
// Machine controller polls a bmc Machine. A connection translated from a bmc
// Machine (annotation conversion.AnnotationMachine) is not polled a second
// time: the Machine controller keeps polling the Machine, and this controller
// copies the Machine's state into the Hardware conditions.
type HardwareReconciler struct {
	client                     client.Client
	recorder                   events.EventRecorder
	bmcClient                  ClientFunc
	powerCheckInterval         time.Duration
	inventoryRefreshInterval   time.Duration
	inventoryCollectionEnabled bool
	nowFunc                    func() time.Time
	// machines is whether bmc Machines are served. Once their CRD is removed,
	// a connection translated from a Machine is polled like any other.
	machines bool
	// retryTimer, if set, replaces the timer that clearRefreshInventoryAnnotation's retries wait
	// on, so tests don't sleep.
	retryTimer retry.Timer
}

// NewHardwareReconciler returns a new HardwareReconciler. Its intervals and the
// inventory kill switch work as for NewMachineReconciler.
func NewHardwareReconciler(c client.Client, recorder events.EventRecorder, bmcClient ClientFunc, powerCheckInterval, inventoryRefreshInterval time.Duration, inventoryCollectionEnabled bool) *HardwareReconciler {
	return &HardwareReconciler{
		client:                     c,
		recorder:                   recorder,
		bmcClient:                  bmcClient,
		powerCheckInterval:         ternary(powerCheckInterval > 0, powerCheckInterval, machineRequeueInterval),
		inventoryRefreshInterval:   ternary(inventoryRefreshInterval > 0, inventoryRefreshInterval, defaultInventoryRefreshInterval),
		inventoryCollectionEnabled: inventoryCollectionEnabled,
		nowFunc:                    time.Now,
		machines:                   true,
	}
}

//+kubebuilder:rbac:groups=tinkerbell.org,resources=hardware,verbs=get;list;watch;patch
//+kubebuilder:rbac:groups=tinkerbell.org,resources=hardware/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=bmc.tinkerbell.org,resources=machines,verbs=get;list;watch
//+kubebuilder:rbac:groups="",resources=secrets;,verbs=get;list;watch
//+kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch;update

// Reconcile reports on the BMC of a Hardware.
func (r *HardwareReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx).WithName("controllers/Hardware").WithValues("hardware", req.NamespacedName)

	hw := &v1alpha2.Hardware{}
	if err := r.client.Get(ctx, req.NamespacedName, hw); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !hw.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	if err := r.reconcileReboot(ctx, logger, hw); err != nil {
		return ctrl.Result{}, err
	}

	before := hw.DeepCopy()
	var (
		conditions = hw.Status.Conditions
		result     ctrl.Result
		err        error
	)
	switch {
	case r.machines && hw.Annotations[conversion.AnnotationMachine] != "":
		conditions, err = r.machineConditions(ctx, hw)
	case hasBMCConnection(hw):
		conditions, result, err = r.poll(ctx, logger, hw)
	default:
		conditions = withoutBMCConditions(conditions)
	}

	if patchErr := r.patchConditions(ctx, before, conditions); patchErr != nil {
		if err != nil {
			logger.Error(err, "reconciling the Hardware BMC failed and its conditions could not be recorded")
		}
		return ctrl.Result{}, patchErr
	}

	return result, err
}

// poll connects to the BMC of hw, which has a connection of its own, reads its
// power state and, when due, its inventory. It returns the resulting conditions.
func (r *HardwareReconciler) poll(ctx context.Context, logger logr.Logger, hw *v1alpha2.Hardware) ([]metav1.Condition, ctrl.Result, error) {
	conditions := append([]metav1.Condition(nil), hw.Status.Conditions...)
	conn := &hw.Spec.BMC.Connection
	logger = logger.WithValues("host", conn.Host)

	creds, err := resolveCredentials(ctx, r.client, hw.Namespace, conn)
	if err != nil {
		// Requeue: the Secret may not exist yet.
		conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionContactable, metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, err.Error())
		conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionPoweredOn, metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, "")
		return conditions, ctrl.Result{}, fmt.Errorf("resolving Hardware %s/%s BMC credentials: %w", hw.Namespace, hw.Name, err)
	}

	bmcClient, err := r.bmcClient(ctx, logger, conn, creds)
	if err != nil {
		logger.Error(err, "BMC connection failed")
		conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionContactable, metav1.ConditionFalse, v1alpha2.HardwareReasonUnreachable, err.Error())
		conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionPoweredOn, metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, "")
		conditions = r.unobservableHealth(conditions, hw, err.Error())
		// requeue as bmc connections can be transient.
		return conditions, ctrl.Result{RequeueAfter: r.powerCheckInterval}, nil
	}
	defer closeBMC(ctx, logger, bmcClient)

	rawState, err := bmcClient.GetPowerState(ctx)
	if err != nil {
		logger.Error(err, "failed to get Hardware power state")
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "GetPowerStateFailed", "GetPowerState", "get power state: %v", err)
		conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionContactable, metav1.ConditionFalse, v1alpha2.HardwareReasonUnreachable, fmt.Sprintf("get power state: %v", err))
		conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionPoweredOn, metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, "")
		conditions = r.unobservableHealth(conditions, hw, err.Error())
	} else {
		conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionContactable, metav1.ConditionTrue, v1alpha2.HardwareReasonReachable, "")
		conditions = r.powerCondition(conditions, hw, toPowerState(rawState))
	}

	// Collect and store BMC inventory, if due, over the same BMC connection.
	// Failures never affect the conditions or the result.
	r.reconcileInventoryIfDue(ctx, logger, bmcClient, hw)

	// From the inventory as stored: one collected just now shows on the next poll. Unless the
	// BMC could not be read just now: that stays Unknown.
	if err != nil {
		return conditions, ctrl.Result{RequeueAfter: r.powerCheckInterval}, nil
	}
	conditions = r.healthCondition(conditions, hw)

	return conditions, ctrl.Result{RequeueAfter: r.powerCheckInterval}, nil
}

// inventoryEnabledFor reports whether the out-of-band inventory of hw is collected.
func (r *HardwareReconciler) inventoryEnabledFor(hw *v1alpha2.Hardware) bool {
	return r.inventoryCollectionEnabled && hw.Annotations[disableOutOfBandInventoryAnnotation] != trueString
}

// unobservableHealth updates the Healthy condition when the BMC could not be read: Unknown, with a
// message that starts with BMCUnreachable, where health was reported before. Where the inventory is
// not collected nothing reports health, so there is no condition. D6 names no reason for it; it is
// Unknown, as for Contactable and PoweredOn.
func (r *HardwareReconciler) unobservableHealth(conditions []metav1.Condition, hw *v1alpha2.Hardware, cause string) []metav1.Condition {
	if !r.inventoryEnabledFor(hw) {
		return withoutCondition(conditions, v1alpha2.HardwareConditionHealthy)
	}
	if meta.FindStatusCondition(conditions, v1alpha2.HardwareConditionHealthy) != nil {
		return r.setCondition(conditions, hw, v1alpha2.HardwareConditionHealthy, metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, "BMCUnreachable: "+cause)
	}
	return conditions
}

// reconcileInventoryIfDue collects the inventory of the BMC of hw when it is due
// (see dueForInventoryRefresh) and writes it to its status.
func (r *HardwareReconciler) reconcileInventoryIfDue(ctx context.Context, logger logr.Logger, bmcClient *bmclib.Client, hw *v1alpha2.Hardware) {
	if !r.inventoryEnabledFor(hw) || !dueForInventoryRefresh(hw, hw, r.inventoryRefreshInterval) {
		return
	}
	if err := reconcileInventory(ctx, r.client, logger, bmcClient, hw); err != nil {
		logger.Error(err, "BMC inventory collection failed")
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "InventoryUnreachable", "GetInventory", "get BMC inventory: %v", err)
		return
	}
	clearRefreshInventoryAnnotation(ctx, r.client, r.recorder, logger, hw, r.retryTimer)
}

// machineConditions returns the conditions of hw, whose connection was
// translated from a bmc Machine, with the state the Machine controller recorded
// for that Machine.
func (r *HardwareReconciler) machineConditions(ctx context.Context, hw *v1alpha2.Hardware) ([]metav1.Condition, error) {
	conditions := append([]metav1.Condition(nil), hw.Status.Conditions...)
	machine := hw.Annotations[conversion.AnnotationMachine]
	ns, name, _ := strings.Cut(machine, "/")
	m := &bmcv1.Machine{}
	if err := r.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, m); err != nil {
		if apierrors.IsNotFound(err) {
			conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionContactable, metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, fmt.Sprintf("bmc Machine %s not found", machine))
			conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionPoweredOn, metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, "")
			return conditions, nil
		}
		return conditions, fmt.Errorf("failed to get Machine %s: %w", machine, err)
	}

	for _, c := range m.Status.Conditions {
		if c.Type != bmcv1.Contactable {
			continue
		}
		status, reason := metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown
		switch c.Status {
		case bmcv1.ConditionTrue:
			status, reason = metav1.ConditionTrue, v1alpha2.HardwareReasonReachable
		case bmcv1.ConditionFalse:
			status, reason = metav1.ConditionFalse, v1alpha2.HardwareReasonUnreachable
		}
		conditions = r.setCondition(conditions, hw, v1alpha2.HardwareConditionContactable, status, reason, c.Message)
		// The Machine's own time says when it became so.
		if !c.LastUpdateTime.IsZero() {
			for i := range conditions {
				if conditions[i].Type == v1alpha2.HardwareConditionContactable && conditions[i].Status == status {
					conditions[i].LastTransitionTime = c.LastUpdateTime
				}
			}
		}
	}
	if m.Status.Power != "" {
		conditions = r.powerCondition(conditions, hw, m.Status.Power)
	}

	return conditions, nil
}

// setCondition sets a condition of hw in conditions. Its lastTransitionTime only
// changes with its status, so polling a BMC whose state stays the same does not
// write the Hardware.
func (r *HardwareReconciler) setCondition(conditions []metav1.Condition, hw *v1alpha2.Hardware, t string, s metav1.ConditionStatus, reason, message string) []metav1.Condition {
	c := metav1.Condition{Type: t, Status: s, Reason: reason, Message: message, ObservedGeneration: hw.Generation, LastTransitionTime: metav1.NewTime(r.nowFunc())}
	for i, old := range conditions {
		if old.Type != t {
			continue
		}
		if old.Status == s {
			c.LastTransitionTime = old.LastTransitionTime
		}
		out := append([]metav1.Condition(nil), conditions...)
		out[i] = c
		return out
	}
	return append(conditions, c)
}

// powerCondition sets PoweredOn from the power state the BMC reports.
func (r *HardwareReconciler) powerCondition(conditions []metav1.Condition, hw *v1alpha2.Hardware, p bmcv1.PowerState) []metav1.Condition {
	switch p {
	case bmcv1.On:
		return r.setCondition(conditions, hw, v1alpha2.HardwareConditionPoweredOn, metav1.ConditionTrue, v1alpha2.HardwareReasonOn, "")
	case bmcv1.Off:
		return r.setCondition(conditions, hw, v1alpha2.HardwareConditionPoweredOn, metav1.ConditionFalse, v1alpha2.HardwareReasonOff, "")
	default:
		return r.setCondition(conditions, hw, v1alpha2.HardwareConditionPoweredOn, metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, "")
	}
}

// patchConditions writes conditions to the status of the Hardware read as
// before, if they changed. The patch holds the conditions only: the inventory
// in the same status has its own writer and field manager.
func (r *HardwareReconciler) patchConditions(ctx context.Context, before *v1alpha2.Hardware, conditions []metav1.Condition) error {
	if equality.Semantic.DeepEqual(before.Status.Conditions, conditions) {
		return nil
	}
	hw := before.DeepCopy()
	hw.Status.Conditions = conditions
	if err := r.client.Status().Patch(ctx, hw, client.MergeFrom(before)); err != nil {
		return fmt.Errorf("failed to patch Hardware %s/%s status conditions: %w", hw.Namespace, hw.Name, err)
	}
	return nil
}

// withoutBMCConditions drops the conditions this controller sets, for Hardware
// that no longer has a BMC.
func withoutBMCConditions(conditions []metav1.Condition) []metav1.Condition {
	var out []metav1.Condition
	for _, c := range conditions {
		if c.Type != v1alpha2.HardwareConditionContactable && c.Type != v1alpha2.HardwareConditionPoweredOn && c.Type != v1alpha2.HardwareConditionHealthy {
			out = append(out, c)
		}
	}
	return out
}

// hardwareBMCChanged lets through the Hardware events that change what this
// controller reports: creation, a changed spec.bmc, a connection translated from
// another Machine or no longer translated, and a requested inventory refresh.
// Other changes, to the spec or to the status this and other controllers write,
// must not start another round of BMC calls; polling is paced by the requeue
// interval.
var hardwareBMCChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		older, ok := e.ObjectOld.(*v1alpha2.Hardware)
		if !ok {
			return false
		}
		newer, ok := e.ObjectNew.(*v1alpha2.Hardware)
		if !ok {
			return false
		}
		return !equality.Semantic.DeepEqual(older.Spec.BMC, newer.Spec.BMC) ||
			older.Annotations[conversion.AnnotationMachine] != newer.Annotations[conversion.AnnotationMachine] ||
			(newer.Annotations[refreshInventoryAnnotation] == trueString && older.Annotations[refreshInventoryAnnotation] != trueString) ||
			rebootRequested(older, newer)
	},
	DeleteFunc: func(event.DeleteEvent) bool { return false },
}

// rebootRequested reports whether newer carries a reboot request older did not.
func rebootRequested(older, newer *v1alpha2.Hardware) bool {
	value, requested := newer.Annotations[RebootAnnotation]
	if !requested {
		return false
	}

	previous, had := older.Annotations[RebootAnnotation]

	return !had || previous != value
}

// SetupWithManager sets up the controller with the Manager. It needs the
// hardwareMachineIndexKey index.
func (r *HardwareReconciler) SetupWithManager(mgr ctrl.Manager, opts ctrlcontroller.Options) error {
	b := ctrl.NewControllerManagedBy(mgr).
		Named("hardware").
		WithOptions(opts).
		For(&v1alpha2.Hardware{}, builder.WithPredicates(hardwareBMCChanged))
	if r.machines {
		b = b.Watches(&bmcv1.Machine{}, handler.EnqueueRequestsFromMapFunc(r.translatedHardware))
	}
	// A changed BMC credential is used at once, not at the next poll.
	b = b.Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(hardwareForSecret(r.client)), builder.WithPredicates(secretChanged))
	return b.Complete(r)
}

// translatedHardware maps a Machine to the Hardware whose connection was
// translated from it, which show its state.
func (r *HardwareReconciler) translatedHardware(ctx context.Context, m client.Object) []reconcile.Request {
	return hardwareOfMachine(ctx, r.client, m, false)
}
