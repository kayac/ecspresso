package ecspresso

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/codedeploy"
	cdTypes "github.com/aws/aws-sdk-go-v2/service/codedeploy/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/schollz/progressbar/v3"
)

type waitUntil string

const (
	waitUntilStable           waitUntil = "stable"
	waitUntilDeployed         waitUntil = "deployed"
	waitUntilPaused           waitUntil = "paused"
	waitUntilCodeDeployPrefix           = "codedeploy:"
	waitUntilECSPrefix                  = "ecs:"
)

func (u waitUntil) Validate() error {
	if u.forECSDeployment() {
		return nil
	}
	if u.forCodeDeployLifecycle() && len(u) > len(waitUntilCodeDeployPrefix) {
		return nil
	}
	if u.forECSLifecycleStage() {
		stage := types.ServiceDeploymentLifecycleStage(u.ecsLifecycleStage())
		if lifecycleStageIndex(stage) < 0 {
			return fmt.Errorf("invalid waitUntil value: %s (expected one of %s)", u, strings.Join(lifecycleStageNames(), ", "))
		}
		return nil
	}
	return fmt.Errorf("invalid waitUntil value: %s (expected: stable, deployed, paused, codedeploy:*, or ecs:*)", u)
}

func (u waitUntil) forECSDeployment() bool {
	return u == waitUntilStable || u == waitUntilDeployed || u == waitUntilPaused
}

func (u waitUntil) forCodeDeployLifecycle() bool {
	return strings.HasPrefix(string(u), waitUntilCodeDeployPrefix)
}

func (u waitUntil) doneMessage() string {
	switch {
	case u == waitUntilPaused, u.forECSLifecycleStage():
		// waitServiceDeployment logs the actual result
		return ""
	case u.forECSDeployment():
		return "service deployment completed"
	case u.forCodeDeployLifecycle():
		return fmt.Sprintf("CodeDeploy lifecycle event %s completed", u.codeDeployLifecycleEvent())
	default:
		return "service deployment completed"
	}
}

func (u waitUntil) codeDeployLifecycleEvent() string {
	if u.forCodeDeployLifecycle() {
		return strings.TrimPrefix(string(u), waitUntilCodeDeployPrefix)
	}
	return ""
}

func (u waitUntil) forECSLifecycleStage() bool {
	return strings.HasPrefix(string(u), waitUntilECSPrefix)
}

func (u waitUntil) ecsLifecycleStage() string {
	if u.forECSLifecycleStage() {
		return strings.TrimPrefix(string(u), waitUntilECSPrefix)
	}
	return ""
}

// lifecycleStages are the deployment lifecycle stages in the order they occur
// during a deployment, as documented in "Deployment lifecycle stages" at
// https://docs.aws.amazon.com/AmazonECS/latest/developerguide/blue-green-deployment-how-it-works.html#blue-green-deployment-stages
// The waiter compares stage positions, so this must not be derived from
// types.ServiceDeploymentLifecycleStage.Values(), whose ordering is documented
// as not guaranteed to be stable across SDK updates. When the SDK introduces a
// new stage (TestLifecycleStageIndex fails), insert it here at the position
// the document above describes.
var lifecycleStages = []types.ServiceDeploymentLifecycleStage{
	types.ServiceDeploymentLifecycleStageReconcileService,
	types.ServiceDeploymentLifecycleStagePreScaleUp,
	types.ServiceDeploymentLifecycleStageScaleUp,
	types.ServiceDeploymentLifecycleStagePostScaleUp,
	types.ServiceDeploymentLifecycleStageTestTrafficShift,
	types.ServiceDeploymentLifecycleStagePostTestTrafficShift,
	types.ServiceDeploymentLifecycleStageProductionTrafficShift,
	types.ServiceDeploymentLifecycleStagePostProductionTrafficShift,
	types.ServiceDeploymentLifecycleStageBakeTime,
	types.ServiceDeploymentLifecycleStageCleanUp,
}

// lifecycleStageIndex returns the position of the stage in the deployment
// lifecycle, or -1 when the stage is unknown (including an empty stage, which
// is what a rolling deployment reports).
func lifecycleStageIndex(stage types.ServiceDeploymentLifecycleStage) int {
	return slices.Index(lifecycleStages, stage)
}

func lifecycleStageNames() []string {
	names := make([]string, 0, len(lifecycleStages))
	for _, s := range lifecycleStages {
		names = append(names, waitUntilECSPrefix+string(s))
	}
	return names
}

type waitFunc func(ctx context.Context, sv *Service) error

type confirmFunc func(ctx context.Context) error

func (confirm confirmFunc) wrap(wait waitFunc) waitFunc {
	if confirm == nil {
		return wait
	}
	return func(ctx context.Context, sv *Service) error {
		if err := wait(ctx, sv); err != nil {
			return err
		}
		return confirm(ctx)
	}
}

func (d *App) WaitFunc(sv *Service, confirm confirmFunc, until waitUntil, deploymentArn ...string) (waitFunc, error) {
	defaultFunc := confirm.wrap(d.WaitServiceStable)
	var knownArn string
	if len(deploymentArn) > 0 {
		knownArn = deploymentArn[0]
	}
	if sv == nil {
		return defaultFunc, nil
	}
	// ECS is the default deployment controller when the service doesn't set
	// one explicitly, so it must behave the same as an explicit ECS controller
	// instead of falling back to the service-stable waiter silently.
	controllerType := types.DeploymentControllerTypeEcs
	if dc := sv.DeploymentController; dc != nil {
		controllerType = dc.Type
	}
	switch controllerType {
	case types.DeploymentControllerTypeCodeDeploy:
		if until.forCodeDeployLifecycle() {
			return d.WaitForCodeDeployLifecycle(until.codeDeployLifecycleEvent()), nil
		}
		if until.forECSLifecycleStage() {
			return nil, fmt.Errorf("unsupported waitUntil: %s (a deployment lifecycle stage is only reported by the ECS deployment controller)", until)
		}
		return d.WaitForCodeDeploy, nil
	case types.DeploymentControllerTypeEcs:
		if until.forECSLifecycleStage() {
			stage := types.ServiceDeploymentLifecycleStage(until.ecsLifecycleStage())
			return d.WaitServiceDeployLifecycleStage(stage, knownArn), nil
		}
		switch until {
		case waitUntilDeployed:
			return confirm.wrap(func(ctx context.Context, sv *Service) error {
				return d.waitServiceDeployed(ctx, knownArn)
			}), nil
		case waitUntilPaused:
			return func(ctx context.Context, sv *Service) error {
				d.LogInfo("Waiting for service deployment paused...(it will take a few minutes)")
				return d.waitServiceDeployment(ctx, knownArn, d.deploymentPaused)
			}, nil
		case waitUntilStable, "":
			return defaultFunc, nil
		default:
			return nil, fmt.Errorf("unsupported waitUntil: %s", until)
		}
	default:
		return nil, fmt.Errorf("unsupported deployment controller type: %s", controllerType)
	}
}

// warnEarlySuccessCriteriaWait warns when waiting for service stable defeats
// early success criteria. The service-stable waiter waits until all tasks are
// running and the previous tasks are removed, so the deployment completing
// early gains nothing. It reports whether a warning was logged.
func (d *App) warnEarlySuccessCriteriaWait(sv *Service, until waitUntil) bool {
	if sv == nil || sv.isCodeDeploy() || !sv.earlySuccessCriteriaEnabled() {
		return false
	}
	switch until {
	case waitUntilStable, "":
		d.LogWarn("early success criteria is enabled but waiting for service stable; the wait continues until all tasks are running and the previous tasks are removed, use --wait-until=deployed to return when the deployment completes")
		return true
	}
	return false
}

func (d *App) confirmPrimaryTD(tdArn string) confirmFunc {
	return func(ctx context.Context) error {
		sv, err := d.DescribeService(ctx)
		if err != nil {
			return err
		}
		if dp, ok := sv.PrimaryDeployment(); ok {
			current := aws.ToString(dp.TaskDefinition)
			d.LogDebug("checking primary deployment %s %s == %s", *dp.Id, current, tdArn)
			if arnToName(current) != arnToName(tdArn) {
				return fmt.Errorf("task definition %s is not deployed yet. PRIMARY deployment is %s", tdArn, current)
			}
			d.LogDebug("task definition %s is deployed", tdArn)
			return nil
		}
		return fmt.Errorf("no primary deployment found")
	}
}

// serviceDeploymentPollInterval is the interval to poll a service deployment.
var serviceDeploymentPollInterval = refreshInterval

// rolledBackServiceDeploymentStatuses are the statuses of a service deployment
// that ECS has rolled back, or is rolling back.
var rolledBackServiceDeploymentStatuses = []types.ServiceDeploymentStatus{
	types.ServiceDeploymentStatusRollbackRequested,
	types.ServiceDeploymentStatusRollbackInProgress,
	types.ServiceDeploymentStatusRollbackSuccessful,
	types.ServiceDeploymentStatusRollbackFailed,
}

// confirmDeployment confirms that the deployment started by deploy is not
// rolled back, and that the task definition is deployed.
//
// confirmPrimaryTD alone cannot detect a rollback when the deployment keeps the
// task definition (refresh, --skip-task-definition, --revision pointing at the
// current revision, or a change of the service attributes only), because the
// service is rolled back to the same task definition.
func (d *App) confirmDeployment(tdArn string) confirmFunc {
	confirmTD := d.confirmPrimaryTD(tdArn)
	return func(ctx context.Context) error {
		if err := d.confirmNotRolledBack(ctx); err != nil {
			return err
		}
		return confirmTD(ctx)
	}
}

// confirmNotRolledBack returns an error when the latest service deployment
// created by this command has been rolled back. It returns nil when the command
// has created no service deployment (e.g. it changed only the desired count).
func (d *App) confirmNotRolledBack(ctx context.Context) error {
	out, err := d.ecs.ListServiceDeployments(ctx, &ecs.ListServiceDeploymentsInput{
		Cluster:   &d.Cluster,
		Service:   &d.Service,
		CreatedAt: &types.CreatedAt{After: aws.Time(d.startedAt)},
	})
	if err != nil {
		return fmt.Errorf("failed to list service deployments: %w", err)
	}
	var latest *types.ServiceDeploymentBrief
	for i, sd := range out.ServiceDeployments {
		if sd.CreatedAt == nil || !sd.CreatedAt.After(d.startedAt) {
			continue
		}
		if latest == nil || sd.CreatedAt.After(*latest.CreatedAt) {
			latest = &out.ServiceDeployments[i]
		}
	}
	if latest == nil {
		d.LogDebug("no service deployment created by this command is found")
		return nil
	}
	d.LogDebug("checking service deployment %s %s", arnToName(aws.ToString(latest.ServiceDeploymentArn)), latest.Status)
	if !slices.Contains(rolledBackServiceDeploymentStatuses, latest.Status) {
		return nil
	}
	if reason := aws.ToString(latest.StatusReason); reason != "" {
		return fmt.Errorf("service deployment has been rolled back: %s (%s)", latest.Status, reason)
	}
	return fmt.Errorf("service deployment has been rolled back: %s", latest.Status)
}

type WaitOption struct {
	WaitUntil string `aliases:"until" help:"Choose whether to wait for service stable, the deployment finishes, or a lifecycle hook pauses. (stable|deployed|paused)" default:"deployed" enum:"stable,deployed,paused"`
}

func (d *App) Wait(ctx context.Context, opt WaitOption) error {
	ctx, cancel := d.Start(ctx)
	defer cancel()

	until := waitUntil(opt.WaitUntil)
	d.LogInfo("waiting for service", "until", string(until))

	sv, err := d.DescribeServiceStatus(ctx, 0)
	if err != nil {
		return err
	}
	d.LogJSON(sv.DeploymentController)
	d.warnEarlySuccessCriteriaWait(sv, until)

	var deploymentArn string
	if !sv.isCodeDeploy() && until != waitUntilStable {
		deploymentArn, err = d.findOngoingServiceDeployment(ctx, sv)
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				return err
			}
			d.LogInfo("No active deployment found")
			if until == waitUntilPaused {
				return nil
			}
			until = waitUntilStable
		}
	}

	doWait, err := d.WaitFunc(sv, nil, until, deploymentArn)
	if err != nil {
		return err
	}
	if err := doWait(ctx, sv); err != nil {
		if errors.Is(err, ErrNotFound) && sv.isCodeDeploy() {
			d.LogInfo(err.Error())
			return d.WaitTaskSetStable(ctx, sv)
		}
		return err
	}

	if msg := until.doneMessage(); msg != "" {
		d.LogInfo(msg)
	}
	return nil
}

func (d *App) WaitServiceStable(ctx context.Context, sv *Service) error {
	d.LogInfo("Waiting for service stable...(it will take a few minutes)")
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	tick := time.NewTicker(refreshInterval)
	defer tick.Stop()
	st := &showState{lastEventAt: time.Now()}
	go func() {
		for {
			select {
			case <-waitCtx.Done():
				return
			case <-tick.C:
				if err := d.showServiceStatus(waitCtx, st); err != nil {
					d.LogWarn(err.Error())
					continue
				}
			}
		}
	}()

	waiter := ecs.NewServicesStableWaiter(d.ecs, func(o *ecs.ServicesStableWaiterOptions) {
		o.MaxDelay = waiterMaxDelay
	})
	if err := waiter.Wait(ctx, d.DescribeServicesInput(), d.Timeout()); err != nil {
		return fmt.Errorf("failed to wait for service stable: %w", err)
	}
	cancel() // stop the showServiceStatus

	<-time.After(delayForServiceChanged)
	// show the service status once more (correct all logs)
	if err := d.showServiceStatus(ctx, st); err != nil {
		d.LogWarn(err.Error())
	}
	return nil
}

func serviceRevisionsSummaries(dp *types.ServiceDeployment) []string {
	lines := []string{}
	revs := []struct {
		types.ServiceRevisionSummary
		revType string
	}{}
	if dp.TargetServiceRevision != nil {
		revs = append(revs, struct {
			types.ServiceRevisionSummary
			revType string
		}{*dp.TargetServiceRevision, "TARGET"})
	}

	for _, rev := range dp.SourceServiceRevisions {
		revs = append(revs, struct {
			types.ServiceRevisionSummary
			revType string
		}{rev, "SOURCE"})
	}
	for _, rev := range revs {
		if rev.RequestedProductionTrafficWeight == nil && rev.RequestedTestTrafficWeight == nil {
			// rolling  ECS deployment without traffic shifting
			lines = append(lines,
				fmt.Sprintf("%s %s pending:%d running:%d",
					rev.revType, arnToName(*rev.Arn), rev.PendingTaskCount, rev.RunningTaskCount,
				),
			)
		} else {
			lines = append(lines,
				fmt.Sprintf("%s %s pending:%d running:%d production:%.1f%% test:%.1f%%",
					rev.revType, arnToName(*rev.Arn), rev.PendingTaskCount, rev.RunningTaskCount,
					aws.ToFloat64(rev.RequestedProductionTrafficWeight), aws.ToFloat64(rev.RequestedTestTrafficWeight),
				),
			)
		}
	}
	return lines
}

// findServiceDeploymentToWait finds the service deployment started by this
// command. ECS creates the service deployment asynchronously after
// UpdateService, and it may take more than a few seconds (especially for the
// blue/green deployments). So when the service has a new primary deployment
// started by this command, it keeps searching instead of treating "not found"
// as "nothing to wait for", which would report success before the deployment
// finishes.
func (d *App) findServiceDeploymentToWait(ctx context.Context) (string, error) {
	deploymentArn, err := d.findActiveECSDeploymentArn(ctx, findServiceDeploymentTimeout, true)
	if err == nil || !errors.Is(err, ErrNotFound) {
		return deploymentArn, err
	}
	sv, err := d.DescribeService(ctx)
	if err != nil {
		return "", err
	}
	if !sv.primaryDeploymentStartedAfter(d.startedAt) {
		return "", fmt.Errorf("no active service deployments found: %w", ErrNotFound)
	}
	d.LogInfo("a new deployment has started but its service deployment is not created yet, waiting...")
	// Search in any status, because the deployment may already be finished
	// (e.g. a rolling deployment without tasks completes in a few seconds).
	d.LogDebug("finding ECS service deployment started by this command...")
	deploymentArn, err = d.findECSDeploymentArn(ctx, findStartedServiceDeploymentTimeout, d.startedAt, nil)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// Do not wrap ErrNotFound. The callers treat it as success.
			return "", fmt.Errorf("a new deployment has started but its service deployment is not found in %s", findStartedServiceDeploymentTimeout)
		}
		return "", err
	}
	return deploymentArn, nil
}

// ongoingServiceDeploymentStatuses are the statuses of a service deployment
// that has not reached a terminal status yet.
var ongoingServiceDeploymentStatuses = []types.ServiceDeploymentStatus{
	types.ServiceDeploymentStatusPending,
	types.ServiceDeploymentStatusInProgress,
	types.ServiceDeploymentStatusStopRequested,
	types.ServiceDeploymentStatusRollbackRequested,
	types.ServiceDeploymentStatusRollbackInProgress,
}

// findOngoingServiceDeployment finds the service deployment to wait for by the
// wait command. The deployment has been started by another command, so it is
// found regardless of when it started, and also while it is rolling back.
//
// ECS creates the service deployment asynchronously, so it may not be created
// yet when wait runs right after "deploy --no-wait". When the primary
// deployment of the service is in progress, it keeps searching for the service
// deployment created after the primary deployment.
func (d *App) findOngoingServiceDeployment(ctx context.Context, sv *Service) (string, error) {
	d.LogDebug("finding ongoing ECS service deployment...")
	deploymentArn, err := d.findECSDeploymentArn(ctx, findServiceDeploymentTimeout, time.Time{}, ongoingServiceDeploymentStatuses)
	if err == nil || !errors.Is(err, ErrNotFound) {
		return deploymentArn, err
	}
	notFound := err
	primary, ok := sv.PrimaryDeployment()
	if !ok || primary.CreatedAt == nil || primary.RolloutState != types.DeploymentRolloutStateInProgress {
		return "", notFound
	}
	timeout := time.Until(primary.CreatedAt.Add(findStartedServiceDeploymentTimeout))
	if timeout <= 0 {
		return "", notFound
	}
	d.LogInfo("a deployment is in progress but its service deployment is not created yet, waiting...")
	sd, err := d.findECSDeployment(ctx, timeout, *primary.CreatedAt, nil)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// Do not wrap ErrNotFound. The caller treats it as nothing to wait for.
			return "", fmt.Errorf("a deployment is in progress but its service deployment is not found in %s", findStartedServiceDeploymentTimeout)
		}
		return "", err
	}
	if !slices.Contains(ongoingServiceDeploymentStatuses, sd.Status) {
		// already finished
		return "", notFound
	}
	return aws.ToString(sd.ServiceDeploymentArn), nil
}

// waitServiceDeployed waits for the service deployment to finish. When the
// command has started no service deployment (e.g. it changed only the desired
// count), it waits for the service to be stable instead, so that the command
// does not return before the tasks are running.
func (d *App) waitServiceDeployed(ctx context.Context, knownDeploymentArn string) error {
	d.LogInfo("Waiting for service deployed...(it will take a few minutes)")
	deploymentArn := knownDeploymentArn
	if deploymentArn == "" {
		var err error
		deploymentArn, err = d.findServiceDeploymentToWait(ctx)
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				return err
			}
			d.LogInfo("No active deployment found")
			return d.WaitServiceStable(ctx, nil)
		}
	}
	return d.waitServiceDeployment(ctx, deploymentArn, nil)
}

// waitServiceDeployment polls the active service deployment until done reports
// true, or until the deployment reaches a terminal status. A nil done waits for
// the deployment to finish. done implementations log their own reason when
// returning true.
func (d *App) waitServiceDeployment(ctx context.Context, knownDeploymentArn string, done func(*types.ServiceDeployment) bool) error {
	deploymentArn := knownDeploymentArn
	if deploymentArn == "" {
		var err error
		deploymentArn, err = d.findServiceDeploymentToWait(ctx)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				d.LogInfo("No active deployment found")
				return nil
			}
			return err
		}
	}
	d.LogInfo("waiting for service deployment", "deployment", arnToName(deploymentArn))

	if done != nil {
		initResp, err := d.ecs.DescribeServiceDeployments(ctx, &ecs.DescribeServiceDeploymentsInput{
			ServiceDeploymentArns: []string{deploymentArn},
		})
		if err == nil && len(initResp.ServiceDeployments) > 0 {
			if dc := initResp.ServiceDeployments[0].DeploymentConfiguration; dc != nil && dc.Strategy == types.DeploymentStrategyRolling {
				d.LogWarn("the deployment strategy is ROLLING. Pause lifecycle hooks and deployment lifecycle stages are only supported with blue/green, linear, and canary strategies. Falling back to waiting for deployment completion.")
			}
		}
	}

	tick := time.NewTicker(serviceDeploymentPollInterval)
	defer tick.Stop()
	st := &showState{lastEventAt: time.Now()}
	var prevStatus types.ServiceDeploymentStatus
	var prevRevisionSummaryOutput string
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		if err := d.showServiceStatus(ctx, st); err != nil {
			d.LogWarn(err.Error())
			continue
		}

		resp, err := d.ecs.DescribeServiceDeployments(ctx, &ecs.DescribeServiceDeploymentsInput{
			ServiceDeploymentArns: []string{deploymentArn},
		})
		if err != nil {
			return fmt.Errorf("failed to describe service deployments: %w", err)
		}
		if len(resp.ServiceDeployments) == 0 {
			// Do not wrap ErrNotFound. The deployment has been found already,
			// so the callers must not treat it as nothing to wait for.
			return fmt.Errorf("service deployment not found: %s", deploymentArn)
		}
		dp := resp.ServiceDeployments[0]

		// show service revision summaries
		lines := serviceRevisionsSummaries(&dp)
		revisionSummaryOutput := strings.Join(lines, "\n")
		if revisionSummaryOutput != prevRevisionSummaryOutput {
			for _, line := range lines {
				d.LogInfo(line)
			}
			prevRevisionSummaryOutput = revisionSummaryOutput
		}

		// check deployment status
		status := dp.Status
		if status != prevStatus {
			d.LogInfo("service deployment status", "status", string(status))
			prevStatus = status
		}
		result, err := evaluateDeploymentStatus(&dp, done)
		if err != nil {
			return err
		}
		switch result {
		case waitDeploymentCompleted:
			if reason := aws.ToString(dp.StatusReason); reason != "" {
				d.LogInfo("service deployment completed", "status", string(status), "reason", reason)
			} else {
				d.LogInfo("service deployment completed", "status", string(status))
			}
			if msg := earlySuccessCriteriaCompletedMessage(&dp); msg != "" {
				esc := dp.DeploymentConfiguration.EarlySuccessCriteria
				d.LogInfo(msg,
					"healthy_percent", aws.ToInt32(esc.HealthyPercent),
					"source_service_revision_cleanup", string(esc.SourceServiceRevisionCleanup),
				)
			}
			return nil
		case waitDeploymentDone:
			// the done func has already logged the reason
			return nil
		default:
			d.LogDebug("Deployment %s, waiting...", status)
		}
	}
}

type waitDeploymentResult int

const (
	waitDeploymentContinue waitDeploymentResult = iota
	waitDeploymentCompleted
	waitDeploymentDone
)

// evaluateDeploymentStatus decides whether polling the service deployment can
// stop. A non-nil done means the caller waits for a condition of this
// deployment (a pause or a lifecycle stage), so a rollback is a failure
// instead of a terminal success: the condition will never be met.
func evaluateDeploymentStatus(dp *types.ServiceDeployment, done func(*types.ServiceDeployment) bool) (waitDeploymentResult, error) {
	switch dp.Status {
	case types.ServiceDeploymentStatusSuccessful:
		return waitDeploymentCompleted, nil
	case types.ServiceDeploymentStatusRollbackSuccessful:
		if done != nil {
			if reason := aws.ToString(dp.StatusReason); reason != "" {
				return waitDeploymentContinue, fmt.Errorf("service deployment has been rolled back: %s", reason)
			}
			return waitDeploymentContinue, fmt.Errorf("service deployment has been rolled back")
		}
		return waitDeploymentCompleted, nil
	case types.ServiceDeploymentStatusStopped, types.ServiceDeploymentStatusRollbackFailed, types.ServiceDeploymentStatusStopRequested:
		if reason := aws.ToString(dp.StatusReason); reason != "" {
			return waitDeploymentContinue, fmt.Errorf("service deployment failed: %s (%s)", dp.Status, reason)
		}
		return waitDeploymentContinue, fmt.Errorf("service deployment failed: %s", dp.Status)
	case types.ServiceDeploymentStatusPending, types.ServiceDeploymentStatusInProgress:
		// The done condition is only meaningful while the deployment is
		// progressing. During a rollback a lifecycle stage can still read as
		// the target, so keep waiting for a terminal status instead.
		if done != nil && done(dp) {
			return waitDeploymentDone, nil
		}
	}
	return waitDeploymentContinue, nil
}

// deploymentPaused reports whether a pause lifecycle hook of the deployment is
// awaiting action.
func (d *App) deploymentPaused(dp *types.ServiceDeployment) bool {
	ids := pausedHookIDs(dp)
	for _, id := range ids {
		d.LogInfo("deployment paused at lifecycle hook",
			"hook_id", id,
			"lifecycle_stage", string(dp.LifecycleStage),
		)
	}
	return len(ids) > 0
}

// earlySuccessCriteriaOf returns the enabled early success criteria of the
// deployment, or nil when the deployment doesn't use it.
func earlySuccessCriteriaOf(dp *types.ServiceDeployment) *types.DeploymentEarlySuccessCriteria {
	if dp == nil || dp.DeploymentConfiguration == nil {
		return nil
	}
	if esc := dp.DeploymentConfiguration.EarlySuccessCriteria; esc != nil && esc.Enable {
		return esc
	}
	return nil
}

// earlySuccessCriteriaCompletedMessage returns the message to log when a
// deployment with early success criteria completes successfully, describing
// what ECS continues to do outside of the deployment. It returns an empty
// string when the message doesn't apply (e.g., the deployment was rolled back).
func earlySuccessCriteriaCompletedMessage(dp *types.ServiceDeployment) string {
	if dp.Status != types.ServiceDeploymentStatusSuccessful {
		return ""
	}
	esc := earlySuccessCriteriaOf(dp)
	if esc == nil {
		return ""
	}
	if esc.SourceServiceRevisionCleanup == types.ServiceRevisionCleanupDeferred {
		return "early success criteria is enabled; remaining tasks are launched and the previous tasks are removed in the background"
	}
	return "early success criteria is enabled; remaining tasks are launched in the background"
}

// pausedHookIDs returns the IDs of pause lifecycle hooks of the deployment
// that are awaiting action.
func pausedHookIDs(dp *types.ServiceDeployment) []string {
	var ids []string
	for _, hook := range dp.LifecycleHookDetails {
		if hook.TargetType == types.DeploymentLifecycleHookTargetTypePause &&
			hook.Status == types.DeploymentLifecycleHookStatusAwaitingAction {
			ids = append(ids, aws.ToString(hook.HookId))
		}
	}
	return ids
}

// WaitServiceDeployLifecycleStage returns a waitFunc that waits until the
// deployment reaches the target lifecycle stage, instead of waiting for the
// whole deployment to finish. This allows returning before a long
// bakeTimeInMinutes elapses.
func (d *App) WaitServiceDeployLifecycleStage(stage types.ServiceDeploymentLifecycleStage, knownDeploymentArn string) waitFunc {
	return func(ctx context.Context, sv *Service) error {
		target := lifecycleStageIndex(stage)
		if target < 0 {
			// An unknown stage would index to -1 and be satisfied by any
			// deployment state immediately, so reject it up front.
			return fmt.Errorf("unknown lifecycle stage: %s (expected one of %s)", stage, strings.Join(lifecycleStageNames(), ", "))
		}
		if err := validateLifecycleStageSupported(sv, stage); err != nil {
			return err
		}
		if sv == nil || sv.DeploymentConfiguration == nil || sv.DeploymentConfiguration.Strategy == "" {
			d.LogWarn("deployment strategy is not set; a ROLLING deployment reports no lifecycle stage, so this waits until the deployment completes")
		}
		d.LogInfo("Waiting for service deployment lifecycle stage...", "stage", string(stage))
		notified := map[string]struct{}{}
		// Stages such as PRODUCTION_TRAFFIC_SHIFT are transient and can be
		// skipped between polls, so compare positions rather than equality.
		return d.waitServiceDeployment(ctx, knownDeploymentArn, func(dp *types.ServiceDeployment) bool {
			if lifecycleStageIndex(dp.LifecycleStage) >= target {
				d.LogInfo("service deployment reached the lifecycle stage", "stage", string(dp.LifecycleStage))
				return true
			}
			// A pause lifecycle hook awaiting action blocks the deployment, so
			// the target stage never arrives until the deployment is continued.
			for _, id := range pausedHookIDs(dp) {
				if _, ok := notified[id]; ok {
					continue
				}
				notified[id] = struct{}{}
				d.LogWarn("deployment is paused at a lifecycle hook; the target lifecycle stage will not be reached until the deployment is continued (run `ecspresso continue`)",
					"hook_id", id,
					"lifecycle_stage", string(dp.LifecycleStage),
					"target_stage", string(stage),
				)
			}
			return false
		})
	}
}

// validateLifecycleStageSupported rejects a lifecycle stage target on a service
// whose deployment never reports one, which would otherwise wait until timeout.
func validateLifecycleStageSupported(sv *Service, stage types.ServiceDeploymentLifecycleStage) error {
	if sv == nil || sv.DeploymentConfiguration == nil {
		return nil
	}
	switch strategy := sv.DeploymentConfiguration.Strategy; strategy {
	case types.DeploymentStrategyBlueGreen, types.DeploymentStrategyLinear, types.DeploymentStrategyCanary:
		return nil
	case "":
		return nil // not set by the service definition, let the deployment decide
	default:
		return fmt.Errorf(
			"waiting for lifecycle stage %s requires a traffic shifting deployment strategy, but the service uses %s",
			stage, strategy,
		)
	}
}

func (d *App) WaitServiceDeployCompleted(ctx context.Context, sv *Service) error {
	d.LogInfo("Waiting for service deployed...(it will take a few minutes)")
	return d.waitServiceDeployment(ctx, "", nil)
}

func (d *App) WaitServiceDeployPaused(ctx context.Context, sv *Service) error {
	d.LogInfo("Waiting for service deployment paused...(it will take a few minutes)")
	return d.waitServiceDeployment(ctx, "", d.deploymentPaused)
}

func (d *App) getCodeDeployDeploymentID(ctx context.Context) (string, error) {
	dp, err := d.findDeploymentInfo(ctx)
	if err != nil {
		return "", err
	}
	out, err := d.codedeploy.ListDeployments(
		ctx,
		&codedeploy.ListDeploymentsInput{
			ApplicationName:     dp.ApplicationName,
			DeploymentGroupName: dp.DeploymentGroupName,
			IncludeOnlyStatuses: []cdTypes.DeploymentStatus{
				cdTypes.DeploymentStatusCreated,
				cdTypes.DeploymentStatusQueued,
				cdTypes.DeploymentStatusInProgress,
				cdTypes.DeploymentStatusReady,
			},
		},
	)
	if err != nil {
		return "", err
	}
	if len(out.Deployments) == 0 {
		return "", fmt.Errorf("No deployments found in progress on CodeDeploy: %w", ErrNotFound)
	}

	return out.Deployments[0], nil
}

func (d *App) WaitForCodeDeploy(ctx context.Context, sv *Service) error {
	d.LogDebug("wait for CodeDeploy")
	dpID, err := d.getCodeDeployDeploymentID(ctx)
	if err != nil {
		return err
	}
	d.LogInfo("waiting for deployment success", "deployment_id", dpID)
	go d.codeDeployProgressBar(ctx, dpID)

	waiter := codedeploy.NewDeploymentSuccessfulWaiter(d.codedeploy, func(o *codedeploy.DeploymentSuccessfulWaiterOptions) {
		o.MaxDelay = waiterMaxDelay
	})
	return waiter.Wait(
		ctx,
		&codedeploy.GetDeploymentInput{DeploymentId: &dpID},
		d.Timeout(),
	)
}

func (d *App) WaitForCodeDeployLifecycle(targetLifecycleEvent string) waitFunc {
	return func(ctx context.Context, sv *Service) error {
		d.LogDebug("wait for CodeDeploy lifecycle event: %s", targetLifecycleEvent)
		dpID, err := d.getCodeDeployDeploymentID(ctx)
		if err != nil {
			return err
		}
		d.LogInfo("waiting for deployment lifecycle event", "event", targetLifecycleEvent, "deployment_id", dpID)

		t := time.NewTicker(refreshInterval)
		defer t.Stop()
		lifecycle2Status := map[string]cdTypes.LifecycleEventStatus{}

		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
			}

			target, err := d.codedeploy.GetDeploymentTarget(ctx, &codedeploy.GetDeploymentTargetInput{
				DeploymentId: &dpID,
				TargetId:     aws.String(d.Cluster + ":" + d.Service),
			})
			if err != nil {
				d.LogWarn(err.Error())
				continue
			}

			dep := target.DeploymentTarget
			d.LogDebug("deployment target status: %s", dep.EcsTarget.Status)

			// Log changes of lifecycle events
			for _, ev := range dep.EcsTarget.LifecycleEvents {
				lifecycleEvent := aws.ToString(ev.LifecycleEventName)
				if lifecycle2Status[lifecycleEvent] != ev.Status {
					if ev.Status != cdTypes.LifecycleEventStatusPending {
						d.LogInfo("lifecycle event status", "event", lifecycleEvent, "status", string(ev.Status))
					}
					lifecycle2Status[lifecycleEvent] = ev.Status
				}
			}

			result, err := evaluateCodeDeployLifecycle(dep.EcsTarget, targetLifecycleEvent)
			if err != nil {
				return err
			}
			switch result {
			case codeDeployLifecycleSucceeded:
				d.LogInfo("lifecycle event completed", "event", targetLifecycleEvent)
				return nil
			case codeDeployLifecycleSkipped:
				d.LogInfo("lifecycle event skipped", "event", targetLifecycleEvent)
				return nil
			case codeDeployLifecycleDeploymentDone:
				d.LogInfo("deployment completed, lifecycle event incomplete", "event", targetLifecycleEvent, "target_status", string(dep.EcsTarget.Status))
				return nil
			}
		}
	}
}

type codeDeployLifecycleResult int

const (
	codeDeployLifecycleContinue codeDeployLifecycleResult = iota
	codeDeployLifecycleSucceeded
	codeDeployLifecycleSkipped
	codeDeployLifecycleDeploymentDone
)

// evaluateCodeDeployLifecycle decides whether waiting for the lifecycle event
// of the CodeDeploy deployment target can stop.
//
// A lifecycle event becomes Skipped when the deployment fails or is stopped
// before it runs. Whether an event can be Skipped in a successful deployment
// is not documented, so a skipped event is a failure only when the deployment
// has failed: another lifecycle event or the target itself is Failed.
func evaluateCodeDeployLifecycle(target *cdTypes.ECSTarget, event string) (codeDeployLifecycleResult, error) {
	if target == nil {
		return codeDeployLifecycleContinue, nil
	}
	failed := target.Status == cdTypes.TargetStatusFailed
	var failedEvent string
	for _, ev := range target.LifecycleEvents {
		if ev.Status == cdTypes.LifecycleEventStatusFailed {
			failed = true
			failedEvent = aws.ToString(ev.LifecycleEventName)
			break
		}
	}
	failedError := func() error {
		if failedEvent != "" {
			return fmt.Errorf("lifecycle event %s is not completed: lifecycle event %s failed", event, failedEvent)
		}
		return fmt.Errorf("lifecycle event %s is not completed: deployment target %s", event, target.Status)
	}

	found := false
	for _, ev := range target.LifecycleEvents {
		if aws.ToString(ev.LifecycleEventName) != event {
			continue
		}
		found = true
		switch ev.Status {
		case cdTypes.LifecycleEventStatusSucceeded:
			return codeDeployLifecycleSucceeded, nil
		case cdTypes.LifecycleEventStatusFailed:
			return codeDeployLifecycleContinue, fmt.Errorf("lifecycle event %s failed", event)
		case cdTypes.LifecycleEventStatusSkipped:
			if failed {
				return codeDeployLifecycleContinue, failedError()
			}
			return codeDeployLifecycleSkipped, nil
		}
	}

	switch target.Status {
	case cdTypes.TargetStatusPending, cdTypes.TargetStatusInProgress:
		return codeDeployLifecycleContinue, nil
	}
	if !found {
		return codeDeployLifecycleContinue, fmt.Errorf("lifecycle event %s not found in deployment", event)
	}
	switch target.Status {
	case cdTypes.TargetStatusSucceeded, cdTypes.TargetStatusReady:
		// Ready: the replacement is waiting for the traffic to be rerouted.
		return codeDeployLifecycleDeploymentDone, nil
	}
	return codeDeployLifecycleContinue, failedError()
}

type showState struct {
	lastEventAt     time.Time
	deploymentsHash []byte
}

func (d *App) showServiceStatus(ctx context.Context, st *showState) error {
	out, err := d.ecs.DescribeServices(ctx, d.DescribeServicesInput())
	if err != nil {
		return fmt.Errorf("failed to describe services: %w", err)
	}
	if len(out.Services) == 0 {
		return fmt.Errorf("service %s is not found: %w", d.Service, ErrNotFound)
	}
	sv := out.Services[0]

	// show events
	sort.SliceStable(sv.Events, func(i, j int) bool {
		return sv.Events[i].CreatedAt.Before(*sv.Events[j].CreatedAt)
	})
	for _, event := range sv.Events {
		if (*event.CreatedAt).After(st.lastEventAt) {
			WriteOutput(serviceEvent(event))
			st.lastEventAt = *event.CreatedAt
		}
	}

	// show deployments
	h := sha256.New()
	lines := make([]string, 0, len(sv.Deployments))
	for _, dep := range sv.Deployments {
		line := formatDeployment(dep)
		lines = append(lines, line)
		h.Write([]byte(line))
	}
	hash := h.Sum(nil)
	// if the deployments are not changed, do not show the deployments.
	if !bytes.Equal(st.deploymentsHash, hash) {
		for _, line := range lines {
			d.LogInfo(line)
		}
	}
	st.deploymentsHash = hash
	return nil
}

func (d *App) codeDeployProgressBar(ctx context.Context, dpID string) error {
	opts := []progressbar.Option{
		progressbar.OptionSetDescription("Traffic shifted"),
		progressbar.OptionSetWidth(20),
	}
	if logFormat == logFormatJSON {
		// disable progress bar in JSON format
		opts = append(opts, progressbar.OptionSetWriter(io.Discard))
	} else {
		opts = append(opts, progressbar.OptionSetWriter(os.Stdout))
		defer func() {
			// append new line after progress bar
			os.Stdout.Write([]byte("\n"))
		}()
	}
	bar := progressbar.NewOptions(100, opts...)
	defer bar.Finish()
	t := time.NewTicker(refreshInterval)
	lcEvents := map[string]cdTypes.LifecycleEventStatus{}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		out, err := d.codedeploy.GetDeploymentTarget(ctx, &codedeploy.GetDeploymentTargetInput{
			DeploymentId: &dpID,
			TargetId:     aws.String(d.Cluster + ":" + d.Service),
		})
		if err != nil {
			d.LogWarn(err.Error())
			continue
		}
		dep := out.DeploymentTarget
		d.LogDebug("status: %s, %s", dep.EcsTarget.Status, *dep.EcsTarget.LastUpdatedAt)
		if dep.EcsTarget.Status != "InProgress" {
			return nil
		}
		for _, ev := range dep.EcsTarget.LifecycleEvents {
			name := *ev.LifecycleEventName
			if lcEvents[name] != ev.Status {
				if ev.Status != cdTypes.LifecycleEventStatusPending {
					d.LogInfo("lifecycle event status", "event", name, "status", string(ev.Status))
				}
				lcEvents[name] = ev.Status
			}
		}
		for _, element := range dep.EcsTarget.TaskSetsInfo {
			d.LogDebug("taskset: %s, %s, %f", element.TaskSetLabel, *element.Status, element.TrafficWeight)
			if *element.Status == "ACTIVE" {
				bar.Set(int(element.TrafficWeight))
			}
		}
	}
}

func (d *App) WaitTaskSetStable(ctx context.Context, sv *Service) error {
	var prev types.StabilityStatus
	for {
		sv, err := d.DescribeService(ctx)
		if err != nil {
			return err
		}
		switch n := len(sv.TaskSets); n {
		case 0:
			d.LogInfo("Waiting task sets available")
		default:
			ts := sv.TaskSets[0]
			if aws.ToString(ts.Status) == "PRIMARY" {
				if prev != ts.StabilityStatus {
					d.LogInfo("waiting for PRIMARY task set stable", "stability_status", string(ts.StabilityStatus))
					if n > 1 {
						d.LogInfo("Waiting a PRIMARY taskset available only")
					}
				}
				if ts.StabilityStatus == types.StabilityStatusSteadyState && n == 1 {
					d.LogInfo("Service is stable now. Completed!")
					return nil
				}
				prev = ts.StabilityStatus
			}
		}
		sleepContext(ctx, 10*time.Second)
	}
}
