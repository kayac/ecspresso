package ecspresso_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	cdTypes "github.com/aws/aws-sdk-go-v2/service/codedeploy/types"
	"github.com/kayac/ecspresso/v3"
)

// TestEvaluateCodeDeployLifecycle checks when waiting for a CodeDeploy
// lifecycle event (--wait-until=codedeploy:<event>) ends, and with which
// result. A deployment that fails before the event must be an error, also when
// the event becomes Skipped or stays Pending (#1176).
func TestEvaluateCodeDeployLifecycle(t *testing.T) {
	const target = "AfterAllowTestTraffic"
	type ev struct {
		name   string
		status cdTypes.LifecycleEventStatus
	}
	events := func(evs ...ev) []cdTypes.LifecycleEvent {
		out := make([]cdTypes.LifecycleEvent, 0, len(evs))
		for _, e := range evs {
			out = append(out, cdTypes.LifecycleEvent{LifecycleEventName: aws.String(e.name), Status: e.status})
		}
		return out
	}
	const (
		pending    = cdTypes.LifecycleEventStatusPending
		inProgress = cdTypes.LifecycleEventStatusInProgress
		succeeded  = cdTypes.LifecycleEventStatusSucceeded
		failed     = cdTypes.LifecycleEventStatusFailed
		skipped    = cdTypes.LifecycleEventStatusSkipped
	)

	tests := []struct {
		name         string
		targetStatus cdTypes.TargetStatus
		events       []cdTypes.LifecycleEvent
		want         ecspresso.CodeDeployLifecycleResult
		wantErr      bool
	}{
		{
			name:         "not started",
			targetStatus: cdTypes.TargetStatusPending,
			events:       events(ev{"BeforeInstall", pending}, ev{target, pending}),
			want:         ecspresso.CodeDeployLifecycleContinue,
		},
		{
			name:         "before the event",
			targetStatus: cdTypes.TargetStatusInProgress,
			events:       events(ev{"BeforeInstall", succeeded}, ev{"Install", inProgress}, ev{target, pending}),
			want:         ecspresso.CodeDeployLifecycleContinue,
		},
		{
			name:         "the event succeeded",
			targetStatus: cdTypes.TargetStatusInProgress,
			events:       events(ev{"BeforeInstall", succeeded}, ev{target, succeeded}, ev{"AllowTraffic", pending}),
			want:         ecspresso.CodeDeployLifecycleSucceeded,
		},
		{
			name:         "the event failed",
			targetStatus: cdTypes.TargetStatusInProgress,
			events:       events(ev{"BeforeInstall", succeeded}, ev{target, failed}),
			wantErr:      true,
		},
		{
			name:         "skipped in a deployment going on",
			targetStatus: cdTypes.TargetStatusInProgress,
			events:       events(ev{"BeforeInstall", succeeded}, ev{target, skipped}, ev{"AllowTraffic", pending}),
			want:         ecspresso.CodeDeployLifecycleSkipped,
		},
		{
			name:         "skipped in a successful deployment",
			targetStatus: cdTypes.TargetStatusSucceeded,
			events:       events(ev{"BeforeInstall", succeeded}, ev{target, skipped}, ev{"AllowTraffic", succeeded}),
			want:         ecspresso.CodeDeployLifecycleSkipped,
		},
		{
			name:         "skipped after an earlier event failed",
			targetStatus: cdTypes.TargetStatusInProgress,
			events:       events(ev{"BeforeInstall", succeeded}, ev{"AfterInstall", failed}, ev{target, skipped}),
			wantErr:      true,
		},
		{
			name:         "skipped in a failed deployment",
			targetStatus: cdTypes.TargetStatusFailed,
			events:       events(ev{"BeforeInstall", succeeded}, ev{target, skipped}),
			wantErr:      true,
		},
		{
			name:         "pending in a failed deployment",
			targetStatus: cdTypes.TargetStatusFailed,
			events:       events(ev{"BeforeInstall", succeeded}, ev{"AfterInstall", failed}, ev{target, pending}),
			wantErr:      true,
		},
		{
			name:         "pending in a stopped deployment",
			targetStatus: cdTypes.TargetStatusSkipped,
			events:       events(ev{"BeforeInstall", succeeded}, ev{target, pending}),
			wantErr:      true,
		},
		{
			name:         "pending in a successful deployment",
			targetStatus: cdTypes.TargetStatusSucceeded,
			events:       events(ev{"BeforeInstall", succeeded}, ev{target, pending}),
			want:         ecspresso.CodeDeployLifecycleDeploymentDone,
		},
		{
			name:         "pending while the traffic waits to be rerouted",
			targetStatus: cdTypes.TargetStatusReady,
			events:       events(ev{"BeforeInstall", succeeded}, ev{target, pending}),
			want:         ecspresso.CodeDeployLifecycleDeploymentDone,
		},
		{
			name:         "not found in a finished deployment",
			targetStatus: cdTypes.TargetStatusSucceeded,
			events:       events(ev{"BeforeInstall", succeeded}),
			wantErr:      true,
		},
		{
			name:         "not found in a deployment going on",
			targetStatus: cdTypes.TargetStatusInProgress,
			events:       events(ev{"BeforeInstall", succeeded}),
			want:         ecspresso.CodeDeployLifecycleContinue,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ecspresso.EvaluateCodeDeployLifecycle(&cdTypes.ECSTarget{
				Status:          tt.targetStatus,
				LifecycleEvents: tt.events,
			}, target)
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected an error, got result %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("result = %v, want %v", got, tt.want)
			}
		})
	}
}
