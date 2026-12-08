/*
Copyright 2022 Tinkerbell.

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
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	bmclib "github.com/bmc-toolbox/bmclib/v2"
	"github.com/go-logr/logr"
	"github.com/tinkerbell/tinkerbell/api/conversion"
	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// Index key for Job Owner UID.
const jobOwnerKey = ".metadata.controller"

// jobTargetIndexKey indexes unfinished Jobs by the BMC they run against.
const jobTargetIndexKey = ".status.target"

// jobQueueRequeueAfter is how long a Job waits before checking again whether the Job ahead of it
// finished.
const jobQueueRequeueAfter = 5 * time.Second

// machineKind is the kind a Hardware's v1alpha1 bmcRef names for a bmc Machine.
const machineKind = "Machine"

// JobReconciler reconciles a Job object.
type JobReconciler struct {
	client client.Client
	// reader reads Jobs from the API server rather than the cache: whether the
	// current operation was already performed is recorded in the Job status, and
	// a stale read must never perform it twice.
	reader           client.Reader
	bmcClientFactory ClientFunc
	nowFunc          func() time.Time
	// tasks is whether bmc Tasks are served. Once their CRD is removed, there
	// are no Tasks of an older Rufio's Jobs to take over.
	tasks bool
	// machines is whether bmc Machines are served: the Jobs of a Machine with a BMC host are Jobs
	// of that BMC (sameBMC).
	machines bool
	// recorder records the events of Jobs; nil records none.
	recorder events.EventRecorder
}

// NewJobReconciler returns a new JobReconciler. reader is used to read the Jobs
// themselves; it should not be a cache.
func NewJobReconciler(c client.Client, reader client.Reader, bmcClientFactory ClientFunc) *JobReconciler {
	return &JobReconciler{
		client:           c,
		reader:           reader,
		bmcClientFactory: bmcClientFactory,
		nowFunc:          time.Now,
		tasks:            true,
		machines:         true,
	}
}

// WithEventRecorder sets the recorder the Job's events are sent to. Without one, none are.
func (r *JobReconciler) WithEventRecorder(recorder events.EventRecorder) *JobReconciler {
	r.recorder = recorder
	return r
}

//+kubebuilder:rbac:groups=bmc.tinkerbell.org,resources=jobs,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=bmc.tinkerbell.org,resources=jobs/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=bmc.tinkerbell.org,resources=jobs/finalizers,verbs=update
//+kubebuilder:rbac:groups=bmc.tinkerbell.org,resources=tasks,verbs=get;list;watch
//+kubebuilder:rbac:groups=bmc.tinkerbell.org,resources=machines,verbs=get;list;watch
//+kubebuilder:rbac:groups=tinkerbell.org,resources=hardware,verbs=get;list;watch
//+kubebuilder:rbac:groups="",resources=configmaps,verbs=get

// Reconcile runs a Job: it performs its operations against the BMC in order,
// one at a time.
//
// The status records the progress: completedOperations counts the operations
// that are done, and while the Job is Running, the Running condition's
// lastUpdateTime is when the next operation (index completedOperations) was
// performed. That operation is then only waited for (a power action until the
// BMC reports the power state it asked for), never performed again.
//
// Jobs created through v1alpha1 that the v1alpha1 Job controller started, by
// creating one bmc Task per action, are taken over: the Tasks that completed
// count as completed operations.
func (r *JobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx).WithName("controllers/Job").WithValues("job", req.NamespacedName)
	logger.Info("Reconciling Job")

	job := &bmc.Job{}
	if err := r.reader.Get(ctx, req.NamespacedName, job); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get Job")
		return ctrl.Result{}, err
	}

	// Deletion is a noop.
	if !job.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	// Job is Completed or Failed is noop.
	if bmc.HasConditionStatus(job.Status.Conditions, bmc.ConditionTypeCompleted, bmc.ConditionStatusTrue) ||
		bmc.HasConditionStatus(job.Status.Conditions, bmc.ConditionTypeFailed, bmc.ConditionStatusTrue) {
		return ctrl.Result{}, nil
	}

	before := job.DeepCopy()
	result, err := r.run(ctx, logger, job)
	if !equality.Semantic.DeepEqual(before.Status, job.Status) {
		// A Job deleted while it was reconciled (a Workflow's cleanup deletes its Jobs) has no status to
		// update, and its cache can lag behind: NotFound is not an error.
		if patchErr := client.IgnoreNotFound(r.client.Status().Patch(ctx, job, client.MergeFrom(before))); patchErr != nil {
			// Not terminal, whatever err is: the status must still be written.
			if err != nil {
				logger.Error(err, "Job step failed and its status could not be recorded")
			}
			return ctrl.Result{}, fmt.Errorf("failed to patch Job %s/%s status: %w", job.Namespace, job.Name, patchErr)
		}
	}

	return result, err
}

// run advances job and updates its status in place.
func (r *JobReconciler) run(ctx context.Context, logger logr.Logger, job *bmc.Job) (ctrl.Result, error) {
	ops := job.Spec.Operations
	completed := int(job.Status.CompletedOperations)
	performedAt, performed := r.performedAt(job)

	if !performed {
		wait, err := r.takeOverV1Alpha1Tasks(ctx, job)
		if err != nil || wait {
			return ctrl.Result{}, err
		}
		completed = int(job.Status.CompletedOperations)
		if wait, err := r.queueBehind(ctx, job, completed); err != nil || wait {
			if wait {
				return ctrl.Result{RequeueAfter: jobQueueRequeueAfter}, nil
			}
			return ctrl.Result{}, err
		}
		if job.Status.StartTime == nil {
			now := metav1.NewTime(r.nowFunc())
			job.Status.StartTime = &now
		}
	}

	if completed >= len(ops) {
		r.complete(job)
		return ctrl.Result{}, nil
	}

	// An operation that was performed and is not done yet fails once it runs
	// longer than its timeout.
	if performed {
		if running := r.nowFunc().Sub(performedAt); running >= operationTimeout(ops[completed]) {
			err := fmt.Errorf("operation %d of %d (%s) timed out after %s", completed+1, len(ops), describeOperation(ops[completed]), running.Round(time.Second))
			r.setCondition(job, bmc.ConditionTypeFailed, err.Error())
			return ctrl.Result{}, reconcile.TerminalError(err)
		}
	}

	// Resolve what the operations still to run need from the cluster before connecting to the BMC,
	// so a bad reference is retried instead of failing the Job after earlier operations have
	// already changed the machine.
	next := completed
	if performed {
		next++
	}
	certs, err := resolveCertificates(ctx, r.client, job.Namespace, ops, next)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("job %s/%s: %w", job.Namespace, job.Name, err)
	}

	target, err := r.connection(ctx, job)
	if err != nil {
		if errors.Is(err, errNoBMC) {
			r.setCondition(job, bmc.ConditionTypeFailed, err.Error())
			return ctrl.Result{}, reconcile.TerminalError(err)
		}
		// Requeue: the Hardware, Machine or Secret may not exist yet.
		err = fmt.Errorf("get Job %s/%s BMC connection: %w", job.Namespace, job.Name, err)
		return ctrl.Result{}, r.failIfStuck(job, ops[completed], completed, len(ops), performed, err)
	}
	// No operation is performed against a BMC whose Hardware disables its Jobs: the Hardware the Job
	// is for, or any Hardware in the namespace of the connection with the same BMC host. An operation
	// performed already is still waited for.
	if target.sameHost, err = hardwareWithBMCHost(ctx, r.client, target.namespace, target.conn.Host); err != nil {
		return ctrl.Result{}, fmt.Errorf("job %s/%s: %w", job.Namespace, job.Name, err)
	}
	if !performed && r.failIfJobsDisabled(job, target, completed) {
		return ctrl.Result{}, reconcile.TerminalError(errJobsDisabled)
	}
	creds, err := resolveCredentials(ctx, r.client, target.namespace, target.conn)
	if err != nil {
		err = fmt.Errorf("resolving connection secret for Job %s/%s: %w", job.Namespace, job.Name, err)
		return ctrl.Result{}, r.failIfStuck(job, ops[completed], completed, len(ops), performed, err)
	}
	logger = logger.WithValues("host", target.conn.Host)
	ops = resolveOperations(ops, bootTarget{hardware: target.hardware})

	bmcClient, err := r.bmcClientFactory(ctx, logger, target.conn, creds)
	if err != nil {
		if performed {
			// BMCs are routinely slow or unreachable for a few seconds right after a
			// power action. Only fail once the operation times out.
			logger.V(1).Info("BMC connection failed while checking a performed operation, will retry", "error", err.Error(), "requeueAfter", powerActionRequeueAfter)
			return ctrl.Result{RequeueAfter: powerActionRequeueAfter}, nil
		}
		logger.Error(err, "BMC connection failed")
		r.setCondition(job, bmc.ConditionTypeFailed, fmt.Sprintf("Failed to connect to BMC: %v", err))
		return ctrl.Result{}, reconcile.TerminalError(err)
	}
	defer closeBMC(ctx, logger, bmcClient)

	for completed < len(ops) {
		// Between operations of the Job, before the next one is performed.
		if !performed && completed > 0 && r.failIfJobsDisabled(job, target, completed) {
			return ctrl.Result{}, reconcile.TerminalError(errJobsDisabled)
		}
		op := ops[completed]
		oplog := logger.WithValues("operation", completed+1, "action", describeOperation(op))
		if !performed {
			oplog.Info("performing operation")
			opCtx, cancel := context.WithTimeout(ctx, operationTimeout(op))
			err := runOperation(opCtx, oplog, op, bmcClient, certs[completed])
			cancel()
			if err != nil {
				md := bmcClient.GetMetadata()
				oplog.Info("failed to perform operation", "providersAttempted", md.ProvidersAttempted, "error", err.Error())
				err = fmt.Errorf("operation %d of %d (%s) failed: %w", completed+1, len(ops), describeOperation(op), err)
				r.setCondition(job, bmc.ConditionTypeFailed, err.Error())
				return ctrl.Result{}, reconcile.TerminalError(err)
			}
			r.setCondition(job, bmc.ConditionTypeRunning, fmt.Sprintf("operation %d of %d: %s", completed+1, len(ops), describeOperation(op)))
		}

		done, err := operationDone(ctx, oplog, op, bmcClient)
		if err != nil {
			oplog.Info("checking the operation failed, will retry", "error", err.Error(), "requeueAfter", powerActionRequeueAfter)
			return ctrl.Result{RequeueAfter: powerActionRequeueAfter}, nil
		}
		if !done {
			oplog.Info("operation not done yet", "requeueAfter", powerActionRequeueAfter)
			return ctrl.Result{RequeueAfter: powerActionRequeueAfter}, nil
		}
		completed++
		job.Status.CompletedOperations = int32(completed) //nolint:gosec // bounded by the number of operations.
		performed = false
	}

	r.complete(job)
	return ctrl.Result{}, nil
}

// errJobsDisabled is the error of a Job that is not run because its Hardware disables Jobs.
var errJobsDisabled = errors.New("job execution is disabled on the BMC")

// failIfJobsDisabled fails job, and says so in an event, when a Hardware of the BMC it runs against
// has spec.bmc.jobs.disabled set (jobConnection.disabledBy), and reports whether it did. completed
// is the number of operations that are done: the Job stops before the next one. Jobs of a BMC no
// Hardware has are not affected.
func (r *JobReconciler) failIfJobsDisabled(job *bmc.Job, target *jobConnection, completed int) bool {
	hw := target.disabledBy()
	if hw == nil {
		return false
	}
	msg := fmt.Sprintf("Job execution is disabled on its BMC: Hardware %s/%s has spec.bmc.jobs.disabled set", hw.Namespace, hw.Name)
	if completed > 0 {
		msg += fmt.Sprintf("; stopped before the next operation, %d of %d operations completed", completed, len(job.Spec.Operations))
	} else {
		msg += "; no operation was performed"
	}
	r.setCondition(job, bmc.ConditionTypeFailed, msg)
	if r.recorder != nil {
		r.recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobsDisabled", "Run", "%s", msg)
	}
	return true
}

// failIfStuck returns err, made terminal and recorded in the Failed condition, when the
// operation the Job is at was not performed yet and the Job could have started it for as long
// as the operation's timeout. The operation timeout otherwise only runs from the moment an
// operation is performed, so a Job whose BMC connection never resolves would retry forever and
// hold up every later Job of its BMC. The Job could start the operation at its startTime: the
// time an earlier operation completed is not recorded, and an operation is only left unperformed
// across reconciles by a Job started before the first one was performed.
func (r *JobReconciler) failIfStuck(job *bmc.Job, op bmc.Operation, completed, total int, performed bool, err error) error {
	if performed || job.Status.StartTime == nil {
		return err
	}
	waited := r.nowFunc().Sub(job.Status.StartTime.Time)
	if waited < operationTimeout(op) {
		return err
	}
	err = fmt.Errorf("operation %d of %d (%s) could not start within %s: %w", completed+1, total, describeOperation(op), waited.Round(time.Second), err)
	r.setCondition(job, bmc.ConditionTypeFailed, err.Error())
	return reconcile.TerminalError(err)
}

// performedAt returns when the operation the Job is at was performed, if it was.
// That is the Running condition's lastUpdateTime: it is only recorded, and
// changed, when an operation is performed. Jobs the v1alpha1 Job controller
// started have no such time.
func (r *JobReconciler) performedAt(job *bmc.Job) (time.Time, bool) {
	for _, c := range job.Status.Conditions {
		if c.Type == bmc.ConditionTypeRunning && c.Status == bmc.ConditionStatusTrue && !c.LastUpdateTime.IsZero() {
			return c.LastUpdateTime.Time, true
		}
	}
	return time.Time{}, false
}

// complete marks the Job completed. Like a v1alpha1 Job, it keeps its Running
// condition.
func (r *JobReconciler) complete(job *bmc.Job) {
	if !bmc.HasConditionStatus(job.Status.Conditions, bmc.ConditionTypeRunning, bmc.ConditionStatusTrue) {
		r.setCondition(job, bmc.ConditionTypeRunning, "")
	}
	r.setCondition(job, bmc.ConditionTypeCompleted, "")
	now := metav1.NewTime(r.nowFunc())
	job.Status.CompletionTime = &now
}

// queueBehind reports whether job, which is not started yet, has to wait for another Job of its
// BMC, and records it in the Queued condition. It clears the condition once job may start.
func (r *JobReconciler) queueBehind(ctx context.Context, job *bmc.Job, completed int) (bool, error) {
	if job.Status.StartTime != nil || completed != 0 {
		return false, nil
	}
	ahead, err := r.jobAhead(ctx, job)
	if err != nil {
		return false, err
	}
	if ahead != nil {
		r.setQueued(job, true, fmt.Sprintf("waiting for Job %s/%s, which runs against the same BMC", ahead.Namespace, ahead.Name))
		return true, nil
	}
	if bmc.HasConditionStatus(job.Status.Conditions, bmc.ConditionTypeQueued, bmc.ConditionStatusTrue) {
		r.setQueued(job, false, "")
	}
	return false, nil
}

// setQueued records whether the Job waits for another Job of its BMC.
func (r *JobReconciler) setQueued(job *bmc.Job, queued bool, message string) {
	status := bmc.ConditionStatusFalse
	if queued {
		status = bmc.ConditionStatusTrue
	}
	job.Status.Conditions = bmc.SetCondition(job.Status.Conditions, bmc.Condition{
		Type:               bmc.ConditionTypeQueued,
		Status:             status,
		Message:            message,
		LastUpdateTime:     metav1.NewTime(r.nowFunc()),
		ObservedGeneration: job.Generation,
	})
}

// jobAhead returns the unfinished Job of the same BMC that job has to wait for, or nil if job may
// start. Jobs of one BMC run one at a time: a Job that started is never overtaken, and of the
// ones that did not, the oldest (creationTimestamp, then name) goes first. Candidates are found
// through the cache but read from the API server, as the Job's progress is decided by its
// status; a Job too new to be in the cache is newer than job and does not go first.
func (r *JobReconciler) jobAhead(ctx context.Context, job *bmc.Job) (*bmc.Job, error) {
	keys, err := r.sameBMC(ctx, job)
	if err != nil {
		return nil, err
	}
	var candidates []client.ObjectKey
	seen := map[client.ObjectKey]bool{client.ObjectKeyFromObject(job): true}
	for _, k := range keys {
		list := &bmc.JobList{}
		opts := []client.ListOption{client.MatchingFields{jobTargetIndexKey: k.target}}
		if k.namespace != "" {
			opts = append(opts, client.InNamespace(k.namespace))
		}
		if err := r.client.List(ctx, list, opts...); err != nil {
			return nil, fmt.Errorf("listing the Jobs of BMC %s: %w", k.target, err)
		}
		for i := range list.Items {
			if key := client.ObjectKeyFromObject(&list.Items[i]); !seen[key] {
				seen[key] = true
				candidates = append(candidates, key)
			}
		}
	}
	var ahead *bmc.Job
	for _, key := range candidates {
		other := &bmc.Job{}
		if err := r.reader.Get(ctx, key, other); err != nil {
			if client.IgnoreNotFound(err) == nil {
				continue
			}
			return nil, fmt.Errorf("getting Job %s: %w", key, err)
		}
		if !other.DeletionTimestamp.IsZero() || jobFinished(other) {
			continue
		}
		goesFirst := other.Status.StartTime != nil || jobOlder(other, job)
		if !goesFirst {
			continue
		}
		// Of several that go first, the one that started, then the oldest, is the one waited for.
		if ahead == nil || (other.Status.StartTime != nil && ahead.Status.StartTime == nil) ||
			((other.Status.StartTime != nil) == (ahead.Status.StartTime != nil) && jobOlder(other, ahead)) {
			ahead = other
		}
	}
	return ahead, nil
}

// jobFinished reports whether job completed or failed.
func jobFinished(job *bmc.Job) bool {
	return bmc.HasConditionStatus(job.Status.Conditions, bmc.ConditionTypeCompleted, bmc.ConditionStatusTrue) ||
		bmc.HasConditionStatus(job.Status.Conditions, bmc.ConditionTypeFailed, bmc.ConditionStatusTrue)
}

// jobOlder reports whether a was created before b, the name breaking a tie.
func jobOlder(a, b *bmc.Job) bool {
	if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.CreationTimestamp.Before(&b.CreationTimestamp)
	}
	return a.Name < b.Name
}

// jobTarget identifies the BMC a Job runs against, as far as it is known without resolving it:
// the Hardware it refers to, the Machine of a v1alpha1 Job, or the host of its own connection.
func jobTarget(job *bmc.Job) string {
	switch {
	case job.Spec.Connection != nil:
		return "host/" + job.Spec.Connection.Host
	case job.Spec.HardwareRef != nil && job.Spec.HardwareRef.Name != "":
		return "hardware/" + job.Namespace + "/" + job.Spec.HardwareRef.Name
	default:
		if m := job.Annotations[conversion.AnnotationMachine]; m != "" {
			return "machine/" + m
		}
	}
	return ""
}

// queueKey is a value of jobTargetIndexKey to look up Jobs by, in namespace, or in any namespace
// if it is empty.
type queueKey struct {
	target, namespace string
}

// sameBMC returns the keys of the Jobs that run against the BMC of job. A Job names its BMC in one
// of several ways (jobTarget), and Jobs that name it differently are found through the BMC host
// once the Job's connection resolves: in the namespace of the connection, the Jobs with a
// connection of their own to that host, and the Jobs of a Hardware or of a v1alpha1 Machine with
// that BMC host. Until the connection resolves, only the Jobs that name the BMC as job does.
func (r *JobReconciler) sameBMC(ctx context.Context, job *bmc.Job) ([]queueKey, error) {
	own := jobTarget(job)
	if own == "" {
		return nil, nil
	}
	keys := []queueKey{{target: own}}
	add := func(target, namespace string) {
		if !slices.ContainsFunc(keys, func(k queueKey) bool { return k.target == target }) {
			keys = append(keys, queueKey{target: target, namespace: namespace})
		}
	}
	target, err := r.connection(ctx, job)
	if err != nil || target.conn.Host == "" {
		// run() reports why the connection does not resolve.
		return keys, nil //nolint:nilerr // the Job is still queued by the way it names its BMC
	}
	host, ns := target.conn.Host, target.namespace
	add("host/"+host, ns)
	hardware, err := hardwareWithBMCHost(ctx, r.client, ns, host)
	if err != nil {
		return nil, err
	}
	for _, hw := range hardware {
		add("hardware/"+hw.Namespace+"/"+hw.Name, "")
	}
	if r.machines {
		machines := &bmcv1.MachineList{}
		if err := r.client.List(ctx, machines, client.InNamespace(ns)); err != nil {
			return nil, fmt.Errorf("listing the bmc Machines in %s: %w", ns, err)
		}
		for _, m := range machines.Items {
			if m.Spec.Connection.Host == host {
				add("machine/"+m.Namespace+"/"+m.Name, "")
			}
		}
	}
	return keys, nil
}

// hardwareBMCHostIndexKey indexes Hardware by the host of its BMC connection.
const hardwareBMCHostIndexKey = ".spec.bmc.host"

// hardwareBMCHostIndexFunc is the IndexerFunc for hardwareBMCHostIndexKey.
func hardwareBMCHostIndexFunc(obj client.Object) []string {
	hw, ok := obj.(*v1alpha2.Hardware)
	if !ok || !hasBMCConnection(hw) {
		return nil
	}
	return []string{hw.Spec.BMC.Host}
}

// hardwareWithBMCHost returns the Hardware in namespace whose BMC host is host, by name.
func hardwareWithBMCHost(ctx context.Context, c client.Reader, namespace, host string) ([]v1alpha2.Hardware, error) {
	if host == "" {
		return nil, nil
	}
	list := &v1alpha2.HardwareList{}
	if err := c.List(ctx, list, client.InNamespace(namespace), client.MatchingFields{hardwareBMCHostIndexKey: host}); err != nil {
		return nil, fmt.Errorf("listing the Hardware in %s with BMC host %s: %w", namespace, host, err)
	}
	slices.SortFunc(list.Items, func(a, b v1alpha2.Hardware) int { return strings.Compare(a.Name, b.Name) })
	return list.Items, nil
}

// jobTargetIndexFunc is the IndexerFunc for jobTargetIndexKey.
func jobTargetIndexFunc(obj client.Object) []string {
	job, ok := obj.(*bmc.Job)
	if !ok || jobFinished(job) {
		return nil
	}
	if t := jobTarget(job); t != "" {
		return []string{t}
	}
	return nil
}

// setCondition sets the condition t of the Job to True. A Job's conditions
// never become False: a v1alpha1 Job's never did.
func (r *JobReconciler) setCondition(job *bmc.Job, t bmc.ConditionType, message string) {
	job.Status.Conditions = bmc.SetCondition(job.Status.Conditions, bmc.Condition{
		Type:               t,
		Status:             bmc.ConditionStatusTrue,
		Message:            message,
		LastUpdateTime:     metav1.NewTime(r.nowFunc()),
		ObservedGeneration: job.Generation,
	})
}

// takeOverV1Alpha1Tasks continues a Job that the v1alpha1 Job controller started:
// for each action, it created a bmc Task owned by the Job, one after the other.
// The completed Tasks count as completed operations (an action is one
// operation). It reports whether to wait for a Task that is still running; the
// Task controller finishes it. A failed Task fails the Job.
func (r *JobReconciler) takeOverV1Alpha1Tasks(ctx context.Context, job *bmc.Job) (bool, error) {
	if !r.tasks {
		return false, nil
	}
	// List the Tasks the Job owns. Match the owner's UID, not its name: Tasks left by a deleted Job
	// of the same name belong to that Job, not to this one.
	tasks := &bmcv1.TaskList{}
	if err := r.client.List(ctx, tasks, client.MatchingFields{jobOwnerKey: string(job.UID)}, client.InNamespace(job.Namespace)); err != nil {
		return false, fmt.Errorf("failed to list owned Tasks for Job %s/%s: %w", job.Namespace, job.Name, err)
	}

	completed := 0
	for _, task := range tasks.Items {
		switch {
		case task.HasCondition(bmcv1.TaskFailed, bmcv1.ConditionTrue):
			err := fmt.Errorf("task %s/%s failed", task.Namespace, task.Name)
			r.setCondition(job, bmc.ConditionTypeFailed, err.Error())
			return false, reconcile.TerminalError(err)
		case task.HasCondition(bmcv1.TaskCompleted, bmcv1.ConditionTrue):
			completed++
		default:
			return true, nil
		}
	}
	if completed > int(job.Status.CompletedOperations) {
		job.Status.CompletedOperations = int32(min(completed, len(job.Spec.Operations)))
	}

	return false, nil
}

// errNoBMC is returned for Jobs that name no BMC at all.
var errNoBMC = errors.New("job has no connection, hardwareRef or machine")

// jobConnection is the BMC a Job runs against.
type jobConnection struct {
	conn *bmc.Connection
	// namespace is where the connection's Secrets and ConfigMap are read: the namespace of the object
	// that holds the connection.
	namespace string
	// hardware is the Hardware the Job is for, if it is for one.
	hardware *v1alpha2.Hardware
	// sameHost is the Hardware in namespace whose BMC host is the connection's host: Hardware of the
	// same BMC, whichever way the Job names it.
	sameHost []v1alpha2.Hardware
}

// disabledBy returns the Hardware of the BMC that disables its Jobs: the one the Job is for, then
// the first by name with the same BMC host. Nil if none does.
func (t *jobConnection) disabledBy() *v1alpha2.Hardware {
	if t.hardware != nil && jobsDisabled(t.hardware) {
		return t.hardware
	}
	for i := range t.sameHost {
		if jobsDisabled(&t.sameHost[i]) {
			return &t.sameHost[i]
		}
	}
	return nil
}

// connection returns the BMC connection of the Job, in order: its own
// connection; the BMC connection of the Hardware it refers to; for Jobs created
// through v1alpha1, the connection of the bmc Machine they named.
func (r *JobReconciler) connection(ctx context.Context, job *bmc.Job) (*jobConnection, error) {
	if job.Spec.Connection != nil {
		return &jobConnection{conn: job.Spec.Connection, namespace: job.Namespace}, nil
	}

	if ref := job.Spec.HardwareRef; ref != nil && ref.Name != "" {
		hw := &v1alpha2.Hardware{}
		if err := r.client.Get(ctx, types.NamespacedName{Namespace: job.Namespace, Name: ref.Name}, hw); err != nil {
			return nil, fmt.Errorf("failed to get Hardware %s/%s: %w", job.Namespace, ref.Name, err)
		}
		if hasBMCConnection(hw) {
			return &jobConnection{conn: &hw.Spec.BMC.Connection, namespace: hw.Namespace, hardware: hw}, nil
		}
		// Hardware created through v1alpha1 whose Machine is not translated yet.
		if ref := conversion.HardwareBMCRef(hw); ref != nil && ref.Kind == machineKind {
			conn, err := machineConnection(ctx, r.client, hw.Namespace, ref.Name)
			if err != nil {
				return nil, err
			}
			return &jobConnection{conn: conn, namespace: hw.Namespace, hardware: hw}, nil
		}
		return nil, fmt.Errorf("hardware %s/%s has no BMC connection", hw.Namespace, hw.Name)
	}

	if ns, name, ok := strings.Cut(job.Annotations[conversion.AnnotationMachine], "/"); ok {
		conn, err := machineConnection(ctx, r.client, ns, name)
		if err != nil {
			return nil, err
		}
		// The Hardware the Machine belongs to says the firmware the Job's boot devices use.
		// Without one (none, or an ambiguous link) boot devices use UEFI, as they do for any Job without a Hardware.
		hw, _ := findLinkedHardware(ctx, r.client, ns, name)
		return &jobConnection{conn: conn, namespace: ns, hardware: hw}, nil
	}

	return nil, errNoBMC
}

// hasBMCConnection reports whether hw has a BMC connection: its spec.bmc is the connection.
func hasBMCConnection(hw *v1alpha2.Hardware) bool {
	return hw.Spec.BMC != nil && hw.Spec.BMC.Host != ""
}

// machineConnection returns the connection of a bmc Machine in its v1alpha2 form.
func machineConnection(ctx context.Context, c client.Client, namespace, name string) (*bmc.Connection, error) {
	machine := &bmcv1.Machine{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, machine); err != nil {
		return nil, fmt.Errorf("failed to get Machine %s/%s: %w", namespace, name, err)
	}
	return conversion.MachineConnectionToV1Alpha2InNamespace(machine.Spec.Connection, machine.Namespace)
}

// closeBMC closes a BMC session, logging the outcome.
func closeBMC(ctx context.Context, logger logr.Logger, bmcClient *bmclib.Client) {
	if err := bmcClient.Close(ctx); err != nil {
		md := bmcClient.GetMetadata()
		logger.Error(err, "BMC close connection failed", "providersAttempted", md.ProvidersAttempted)
		return
	}
	md := bmcClient.GetMetadata()
	logger.Info("BMC connection closed", "successfulCloseConns", md.SuccessfulCloseConns, "providersAttempted", md.ProvidersAttempted, "successfulProvider", md.SuccessfulProvider)
}

// SetupWithManager sets up the controller with the Manager.
//
// Only changes to a Job's spec start a reconcile: its status is written here and
// the next step of a running Job is requeued explicitly, so a status update does
// not cause another round of BMC calls. Tasks of Jobs the v1alpha1 Job
// controller started are watched so those Jobs continue when their Task ends.
func (r *JobReconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager, opts ctrlcontroller.Options) error {
	b := ctrl.NewControllerManagedBy(mgr).
		WithOptions(opts).
		For(&bmc.Job{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		// A changed BMC credential is used at once, not at the next retry.
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(jobForSecret(r.client)), builder.WithPredicates(secretChanged))
	if !r.tasks {
		return b.Complete(r)
	}

	if err := mgr.GetFieldIndexer().IndexField(
		ctx,
		&bmcv1.Task{},
		jobOwnerKey,
		TaskOwnerIndexFunc,
	); err != nil {
		return err
	}

	return b.Watches(
		&bmcv1.Task{},
		handler.EnqueueRequestForOwner(
			mgr.GetScheme(),
			mgr.GetRESTMapper(),
			&bmc.Job{},
			handler.OnlyControllerOwner(),
		),
	).Complete(r)
}

// TaskOwnerIndexFunc is Indexer func which returns the owner UID for obj.
func TaskOwnerIndexFunc(obj client.Object) []string {
	task, ok := obj.(*bmcv1.Task)
	if !ok {
		return nil
	}

	owner := metav1.GetControllerOf(task)
	if owner == nil {
		return nil
	}

	// Check if owner is Job
	if owner.Kind != "Job" || owner.APIVersion != bmcv1.GroupVersion.String() {
		return nil
	}

	return []string{string(owner.UID)}
}
