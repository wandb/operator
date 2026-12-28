/*
Copyright 2025.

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
	"fmt"
	"time"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	v2 "github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/internal/observability/supportbundle"
	"github.com/wandb/operator/internal/observability/telemetry"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/spec/channel/deployer"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/source"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// WeightsAndBiasesReconciler reconciles a WeightsAndBiases object
type WeightsAndBiasesReconciler struct {
	client.Client
	IsAirgapped        bool
	DeployerClient     deployer.DeployerInterface
	Scheme             *runtime.Scheme
	Recorder           record.EventRecorder
	DryRun             bool
	Debug              bool
	EnableV2           bool
	TelemetryConfigRef types.NamespacedName
	telemetryWatches   *telemetryWatches
}

//+kubebuilder:rbac:groups="",resources=configmaps;events;persistentvolumeclaims;secrets;serviceaccounts;services,verbs=update;delete;get;list;create;patch;watch
//+kubebuilder:rbac:groups="",resources=endpoints;nodes;nodes/spec;nodes/stats;nodes/metrics;nodes/proxy;namespaces;namespaces/status;replicationcontrollers;replicationcontrollers/status;resourcequotas;pods;pods/log;pods/status,verbs=get;list;watch
// managed Redis labels its Pods/PVCs for W&B ownership tracking (opstree.ensurePodLabels)
//+kubebuilder:rbac:groups="",resources=pods,verbs=patch
//+kubebuilder:rbac:groups=metrics.k8s.io,resources=pods,verbs=get;list
//+kubebuilder:rbac:groups=apps,resources=deployments/status;daemonsets/status;replicasets/status;statefulsets/status,verbs=get
//+kubebuilder:rbac:groups=apps,resources=deployments;controllerrevisions;daemonsets;replicasets;statefulsets,verbs=update;delete;get;list;create;patch;watch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=weightsandbiases,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=weightsandbiases/finalizers,verbs=update
//+kubebuilder:rbac:groups=apps.wandb.com,resources=weightsandbiases/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=autoscaling,resources=horizontalpodautoscalers,verbs=update;delete;get;list;patch;create;watch
//+kubebuilder:rbac:groups=batch,resources=cronjobs;jobs,verbs=get;list;watch;create;delete;update;patch
//+kubebuilder:rbac:groups=clickhouse.altinity.com,resources=clickhouseinstallations,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=clickhouse.altinity.com,resources=clickhouseinstallations/status,verbs=get
//+kubebuilder:rbac:groups=clickhouse-keeper.altinity.com,resources=clickhousekeeperinstallations,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=clickhouse-keeper.altinity.com,resources=clickhousekeeperinstallations/status,verbs=get
//+kubebuilder:rbac:groups=cloud.google.com,resources=backendconfigs,verbs=update;delete;get;list;patch;create;watch
//+kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=list;watch
//+kubebuilder:rbac:groups=grafana.integreatly.org,resources=grafanas;grafanadashboards;grafanadatasources,verbs=get;list;watch
//+kubebuilder:rbac:groups=grafana.integreatly.org,resources=grafanas/status;grafanadashboards/status;grafanadatasources/status,verbs=get
//+kubebuilder:rbac:groups=seaweed.seaweedfs.com,resources=seaweeds,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=seaweed.seaweedfs.com,resources=seaweeds/status,verbs=get
//+kubebuilder:rbac:groups=moco.cybozu.com,resources=mysqlclusters,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=moco.cybozu.com,resources=mysqlclusters/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=operator.victoriametrics.com,resources=vmagents;vmalerts;vmnodescrapes;vmpodscrapes;vmrules;vmservicescrapes;vmsingles;vlsingles;vtsingles,verbs=get;list;watch
//+kubebuilder:rbac:groups=operator.victoriametrics.com,resources=vmagents/status;vmalerts/status;vmsingles/status;vlsingles/status;vtsingles/status,verbs=get
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways;httproutes;backendtlspolicies,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways/status;backendtlspolicies/status,verbs=get
//+kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses;networkpolicies,verbs=update;delete;get;list;create;patch;watch
//+kubebuilder:rbac:groups=networking.k8s.io,resources=ingressclasses,verbs=get;list;watch
//+kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses/status,verbs=get;list;watch
//+kubebuilder:rbac:groups=gateway.nginx.org,resources=clientsettingspolicies,verbs=update;delete;get;list;create;patch;watch
//+kubebuilder:rbac:groups=networking.gke.io,resources=healthcheckpolicies,verbs=update;delete;get;list;create;patch;watch
//+kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=update;delete;get;list;patch;create;watch
//+kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings;clusterroles;clusterrolebindings,verbs=update;delete;get;list;patch;create;watch
//+kubebuilder:rbac:groups=redis.redis.opstreelabs.in,resources=redis;redissentinels;redisreplications,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=redis.redis.opstreelabs.in,resources=redis/status,verbs=get
//+kubebuilder:rbac:groups=security.openshift.io,resources=securitycontextconstraints,resourceNames=nonroot-v2,verbs=use
//+kubebuilder:rbac:urls=/metrics,verbs=get

// Deprecated/Erroneously required RBAC rules
//+kubebuilder:rbac:groups=extensions,resources=daemonsets;deployments;replicasets;ingresses;ingresses/status,verbs=get;list;watch

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.14.1/pkg/reconcile
func (r *WeightsAndBiasesReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrllog.FromContext(ctx)
	log.Info(
		"=== Reconciling Weights & Biases V2 instance...",
		"NamespacedName", req.NamespacedName,
		"Name", req.Name,
		"start", true,
	)

	wandb := &apiv2.WeightsAndBiases{}

	if err := r.Get(ctx, req.NamespacedName, wandb); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	telemetryConfig, err := r.loadTelemetryConfig(ctx)
	if err != nil {
		log.Error(err, "failed to load telemetry configuration", "configMap", r.TelemetryConfigRef)
		return ctrl.Result{}, err
	}
	return v2.Reconcile(ctx, r.Client, r.Recorder, wandb, telemetryConfig)
}

// Delete was taken from original v1 reconciler
func (r *WeightsAndBiasesReconciler) Delete(e event.DeleteEvent) bool {
	return !e.DeleteStateUnknown
}

// SetupWithManager sets up the controller with the Manager.
func (r *WeightsAndBiasesReconciler) SetupWithManager(mgr ctrl.Manager) error {
	var b = ctrl.NewControllerManagedBy(mgr).
		For(&apiv2.WeightsAndBiases{}).
		// Applications carry plain (non-controller) owner refs; without
		// MatchEveryOwner this watch never fires and app status changes stop
		// refreshing status.wandb.applications once the estate settles.
		Owns(&apiv2.Application{}, builder.MatchEveryOwner).
		Owns(&batchv1.Job{}).
		Owns(&corev1.Secret{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&networkingv1.Ingress{}).
		// Support-bundle Jobs are owned by their CronJob, so map them back through their labels.
		Watches(&batchv1.Job{}, handler.EnqueueRequestsFromMapFunc(mapSupportBundleJobToWandb)).
		// Managed-store StatefulSets belong to the vendor operators; without this
		// watch a size change would only be noticed on the periodic requeue.
		Watches(
			&appsv1.StatefulSet{},
			handler.EnqueueRequestsFromMapFunc(r.mapManagedStatefulSetToWandb),
			builder.WithPredicates(statefulSetRolloutChanged()),
		)
	if utils.IsRegistered(r.Scheme, &gatewayv1.Gateway{}) {
		b = b.Watches(&gatewayv1.Gateway{}, handler.EnqueueRequestsFromMapFunc(r.mapGatewayToWandb))
	}
	if utils.IsRegistered(r.Scheme, &mocov1beta2.MySQLCluster{}) {
		b = b.Owns(&mocov1beta2.MySQLCluster{})
	}
	if r.TelemetryConfigRef.Name != "" {
		b = b.Watches(
			&corev1.ConfigMap{},
			handler.EnqueueRequestsFromMapFunc(r.mapTelemetryConfigToWandb),
			builder.WithPredicates(predicate.NewPredicateFuncs(r.isTelemetryConfig)),
		)
	}

	controller, err := b.Build(r)
	if err != nil || r.TelemetryConfigRef.Name == "" {
		return err
	}
	r.telemetryWatches = &telemetryWatches{
		manager:    mgr,
		controller: controller,
		loadConfig: r.loadTelemetryConfig,
		requests:   r.allWandbRequests,
		changed:    make(chan struct{}, 1),
	}
	return mgr.Add(r.telemetryWatches)
}

func (r *WeightsAndBiasesReconciler) loadTelemetryConfig(ctx context.Context) (telemetry.TelemetryRuntimeConfig, error) {
	if r.TelemetryConfigRef.Name == "" {
		return telemetry.DefaultTelemetryRuntimeConfig(), nil
	}

	return telemetry.LoadTelemetryRuntimeConfigFromConfigMap(
		ctx,
		r.Client,
		r.TelemetryConfigRef,
		telemetry.DefaultTelemetryRuntimeConfig(),
	)
}

func (r *WeightsAndBiasesReconciler) isTelemetryConfig(obj client.Object) bool {
	return client.ObjectKeyFromObject(obj) == r.TelemetryConfigRef
}

func (r *WeightsAndBiasesReconciler) mapTelemetryConfigToWandb(ctx context.Context, obj client.Object) []ctrl.Request {
	if !r.isTelemetryConfig(obj) {
		return nil
	}
	if r.telemetryWatches != nil {
		// The shared watches still need to follow the config after the last CR is deleted.
		r.telemetryWatches.refresh()
	}
	return r.allWandbRequests(ctx)
}

func (r *WeightsAndBiasesReconciler) allWandbRequests(ctx context.Context) []ctrl.Request {
	wandbList := &apiv2.WeightsAndBiasesList{}
	if err := r.List(ctx, wandbList); err != nil {
		return nil
	}

	requests := make([]ctrl.Request, 0, len(wandbList.Items))
	for i := range wandbList.Items {
		requests = append(requests, ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(&wandbList.Items[i]),
		})
	}

	return requests
}

const telemetryWatchRetryInterval = 10 * time.Second

type telemetryWatchScope struct {
	mode      string
	namespace string
}

type telemetryWatches struct {
	manager    ctrl.Manager
	controller controller.Controller
	loadConfig func(context.Context) (telemetry.TelemetryRuntimeConfig, error)
	requests   func(context.Context) []ctrl.Request
	changed    chan struct{}
}

func (w *telemetryWatches) refresh() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

func (w *telemetryWatches) NeedLeaderElection() bool { return true }

func (w *telemetryWatches) Start(ctx context.Context) error {
	var running telemetryWatchScope
	var stop func()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.changed:
			cfg, err := w.loadConfig(ctx)
			if err != nil {
				w.manager.GetLogger().WithName("telemetry-watches").Error(err, "Could not load telemetry configuration")
				continue
			}
			var desired telemetryWatchScope
			if cfg.Enabled && cfg.Namespace != "" {
				desired = telemetryWatchScope{mode: cfg.Mode, namespace: cfg.Namespace}
			}
			if desired == running {
				continue
			}
			if stop != nil {
				stop()
				stop = nil
			}
			running = desired
			if running == (telemetryWatchScope{}) {
				continue
			}
			watchCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func(scope telemetryWatchScope) {
				defer close(done)
				w.run(watchCtx, scope)
			}(running)
			stop = func() {
				cancel()
				<-done
			}
		}
	}
}

func (w *telemetryWatches) run(ctx context.Context, scope telemetryWatchScope) {
	log := w.manager.GetLogger().WithName("telemetry-watches").WithValues("mode", scope.mode, "namespace", scope.namespace)
	loggedMissingAPI := false
	// A cache with per-kind selectors resolves the APIs at construction time.
	_ = wait.PollUntilContextCancel(ctx, telemetryWatchRetryInterval, true, func(ctx context.Context) (bool, error) {
		err := w.watch(ctx, scope)
		if err == nil || ctx.Err() != nil {
			return false, nil
		}
		if apimeta.IsNoMatchError(err) {
			if !loggedMissingAPI {
				log.Info("Waiting for telemetry APIs before starting watches", "error", err.Error())
				loggedMissingAPI = true
			}
		} else {
			log.Error(err, "Could not start telemetry watches")
		}
		return false, nil
	})
}

func (w *telemetryWatches) watch(ctx context.Context, scope telemetryWatchScope) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	refs := telemetry.ResourceRefs(telemetry.TelemetryRuntimeConfig{Enabled: true, Mode: scope.mode, Namespace: scope.namespace})
	objects := make([]*unstructured.Unstructured, 0, len(refs))
	selectors := make(map[client.Object]cache.ByObject, len(refs))
	for _, ref := range refs {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(ref.GVK)
		objects = append(objects, obj)
		selectors[obj] = cache.ByObject{Field: fields.OneTermEqualSelector("metadata.name", ref.Name)}
	}
	watchCache, err := cache.New(w.manager.GetConfig(), cache.Options{
		HTTPClient:        w.manager.GetHTTPClient(),
		Scheme:            w.manager.GetScheme(),
		Mapper:            w.manager.GetRESTMapper(),
		DefaultNamespaces: map[string]cache.Config{scope.namespace: {}},
		ByObject:          selectors,
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	watchHandler := handler.TypedFuncs[*unstructured.Unstructured, ctrl.Request]{
		CreateFunc: func(ctx context.Context, _ event.TypedCreateEvent[*unstructured.Unstructured], q workqueue.TypedRateLimitingInterface[ctrl.Request]) {
			w.enqueueAll(ctx, q)
		},
		UpdateFunc: func(ctx context.Context, _ event.TypedUpdateEvent[*unstructured.Unstructured], q workqueue.TypedRateLimitingInterface[ctrl.Request]) {
			w.enqueueAll(ctx, q)
		},
		DeleteFunc: func(ctx context.Context, _ event.TypedDeleteEvent[*unstructured.Unstructured], q workqueue.TypedRateLimitingInterface[ctrl.Request]) {
			w.enqueueAll(ctx, q)
		},
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	sources := make([]source.SyncingSource, 0, len(refs))
	for i, obj := range objects {
		sources = append(sources, source.Kind(watchCache, obj, watchHandler, telemetryWatchPredicate(refs[i])))
	}
	if err := w.controller.Watch(telemetryWatchSource{ctx: watchCtx, sources: sources, onSync: w.enqueueAll}); err != nil {
		return err
	}
	return watchCache.Start(watchCtx)
}

func (w *telemetryWatches) enqueueAll(ctx context.Context, queue workqueue.TypedRateLimitingInterface[ctrl.Request]) {
	if ctx.Err() != nil {
		return
	}
	for _, request := range w.requests(ctx) {
		queue.Add(request)
	}
}

// The watch session owns cancellation even though it feeds the controller's queue.
type telemetryWatchSource struct {
	ctx     context.Context
	sources []source.SyncingSource
	onSync  func(context.Context, workqueue.TypedRateLimitingInterface[ctrl.Request])
}

func (s telemetryWatchSource) Start(_ context.Context, queue workqueue.TypedRateLimitingInterface[ctrl.Request]) error {
	for _, src := range s.sources {
		if err := src.Start(s.ctx, queue); err != nil {
			return err
		}
	}
	go func() {
		for _, src := range s.sources {
			if err := src.WaitForSync(s.ctx); err != nil || s.ctx.Err() != nil {
				return
			}
		}
		// An empty initial list still matters after a CRD or permission arrives.
		s.onSync(s.ctx, queue)
	}()
	return nil
}

func telemetryWatchPredicate(ref telemetry.ResourceRef) predicate.TypedFuncs[*unstructured.Unstructured] {
	matches := func(obj *unstructured.Unstructured) bool {
		return obj != nil && obj.GetName() == ref.Name && obj.GetNamespace() == ref.Namespace && obj.GroupVersionKind() == ref.GVK
	}
	return predicate.TypedFuncs[*unstructured.Unstructured]{
		CreateFunc: func(e event.TypedCreateEvent[*unstructured.Unstructured]) bool { return matches(e.Object) },
		DeleteFunc: func(e event.TypedDeleteEvent[*unstructured.Unstructured]) bool { return matches(e.Object) },
		UpdateFunc: func(e event.TypedUpdateEvent[*unstructured.Unstructured]) bool {
			return matches(e.ObjectNew) && matches(e.ObjectOld) && telemetry.ObjectReady(e.ObjectOld) != telemetry.ObjectReady(e.ObjectNew)
		},
	}
}

func mapSupportBundleJobToWandb(_ context.Context, obj client.Object) []ctrl.Request {
	labels := obj.GetLabels()
	if labels[common.WandbComponentLabel] != supportbundle.Component {
		return nil
	}
	return []ctrl.Request{{
		Namespace: labels[common.WandbNamespaceLabel],
		Name:      labels[common.WandbNameLabel]}}
}

func (r *WeightsAndBiasesReconciler) mapGatewayToWandb(ctx context.Context, obj client.Object) []ctrl.Request {
	gateway, ok := obj.(*gatewayv1.Gateway)
	if !ok {
		return nil
	}

	wandbList := &apiv2.WeightsAndBiasesList{}
	if err := r.List(ctx, wandbList); err != nil {
		return nil
	}

	requests := make([]ctrl.Request, 0)
	for i := range wandbList.Items {
		wandb := &wandbList.Items[i]
		if !gatewayMatchesWandb(gateway, wandb) {
			continue
		}
		requests = append(requests, ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(wandb),
		})
	}

	return requests
}

func gatewayMatchesWandb(gateway *gatewayv1.Gateway, wandb *apiv2.WeightsAndBiases) bool {
	if wandb.Spec.Networking.Mode != apiv2.NetworkingModeGatewayAPI || wandb.Spec.Networking.GatewayAPI == nil {
		return false
	}

	if wandb.Spec.Networking.GatewayAPI.Gateway.Managed {
		return gateway.Namespace == wandb.Namespace &&
			gateway.Name == fmt.Sprintf("%s-gateway", wandb.Name)
	}

	ref := wandb.Spec.Networking.GatewayAPI.Gateway.GatewayRef
	if ref == nil {
		return false
	}

	namespace := ref.Namespace
	if namespace == "" {
		namespace = wandb.Namespace
	}

	return gateway.Namespace == namespace && gateway.Name == ref.Name
}
