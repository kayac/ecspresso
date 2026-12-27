package ecspresso_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/smithy-go/middleware"
	"github.com/kayac/ecspresso/v3"
)

const (
	testOldTD = "arn:aws:ecs:ap-northeast-1:123456789012:task-definition/test:1"
	testNewTD = "arn:aws:ecs:ap-northeast-1:123456789012:task-definition/test:2"
)

// newWaitTestApp returns an App whose ECS client answers the requests with
// handle instead of sending them.
func newWaitTestApp(t *testing.T, handle func(input any) (any, error)) *ecspresso.App {
	t.Helper()
	mock := func(stack *middleware.Stack) error {
		return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("test-wait", func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
			out, err := handle(in.Parameters)
			return middleware.InitializeOutput{Result: out}, middleware.Metadata{}, err
		}), middleware.Before)
	}
	ecspresso.SetAWSV2ConfigLoadOptionsFunc([]func(*config.LoadOptions) error{
		config.WithRegion("ap-northeast-1"),
		config.WithCredentialsProvider(aws.AnonymousCredentials{}),
		config.WithAPIOptions([]func(*middleware.Stack) error{mock}),
	})
	t.Cleanup(ecspresso.ResetAWSV2ConfigLoadOptionsFunc)
	app, err := ecspresso.New(t.Context(), &ecspresso.CLIOptions{ConfigFilePath: "tests/run-with-sv.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func describeServicesOutput(primaryTD string) *ecs.DescribeServicesOutput {
	return &ecs.DescribeServicesOutput{
		Services: []types.Service{{
			ServiceName:    aws.String("test"),
			Status:         aws.String("ACTIVE"),
			TaskDefinition: aws.String(primaryTD),
			Deployments: []types.Deployment{{
				Id:             aws.String("ecs-svc/1"),
				Status:         aws.String("PRIMARY"),
				TaskDefinition: aws.String(primaryTD),
			}},
		}},
	}
}

var rolledBackStatuses = []types.ServiceDeploymentStatus{
	types.ServiceDeploymentStatusRollbackRequested,
	types.ServiceDeploymentStatusRollbackInProgress,
	types.ServiceDeploymentStatusRollbackSuccessful,
	types.ServiceDeploymentStatusRollbackFailed,
}

// TestDeployWaitResult checks every combination of the wait condition, the
// status of the service deployment started by deploy, and whether the task
// definition changes: deploy (and refresh) must fail when the deployment is
// rolled back, also when the service is rolled back to the same task
// definition (#1165).
//
// The wait itself is not run. For deployed, evaluateDeploymentStatus decides
// whether the wait ends; for stable, the services-stable waiter ends when the
// service is stable, which it is after any terminal status. Then the
// confirmation of deploy runs, as WaitFunc does.
func TestDeployWaitResult(t *testing.T) {
	startedAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	statuses := []types.ServiceDeploymentStatus{
		"", // the command started no service deployment
		types.ServiceDeploymentStatusSuccessful,
		types.ServiceDeploymentStatusStopped,
		types.ServiceDeploymentStatusInProgress,
	}
	statuses = append(statuses, rolledBackStatuses...)

	for _, until := range []string{"deployed", "stable"} {
		for _, sameTD := range []bool{false, true} {
			for _, status := range statuses {
				name := fmt.Sprintf("%s/sameTD=%v/status=%s", until, sameTD, status)
				t.Run(name, func(t *testing.T) {
					target := testNewTD
					if sameTD {
						target = testOldTD
					}
					rolledBack := slices.Contains(rolledBackStatuses, status)
					primary := target
					if rolledBack {
						primary = testOldTD // ECS rolls the service back to the source revision
					}

					var gotErr error
					if until == "deployed" && status != "" {
						dp := &types.ServiceDeployment{Status: status, StatusReason: aws.String("circuit breaker")}
						result, err := ecspresso.EvaluateDeploymentStatus(dp, nil)
						if err != nil {
							gotErr = err
						} else if result == ecspresso.WaitDeploymentContinue {
							t.Skip("the wait does not end in this status")
						}
					}
					if gotErr == nil {
						app := newWaitTestApp(t, func(input any) (any, error) {
							switch in := input.(type) {
							case *ecs.ListServiceDeploymentsInput:
								if in.CreatedAt == nil || !aws.ToTime(in.CreatedAt.After).Equal(startedAt) {
									t.Errorf("service deployments must be listed after the start of the command, got %v", in.CreatedAt)
								}
								out := &ecs.ListServiceDeploymentsOutput{}
								if status != "" {
									out.ServiceDeployments = []types.ServiceDeploymentBrief{{
										ServiceDeploymentArn: aws.String("arn:aws:ecs:ap-northeast-1:123456789012:service-deployment/default/test/new"),
										Status:               status,
										StatusReason:         aws.String("circuit breaker"),
										CreatedAt:            aws.Time(startedAt.Add(time.Second)),
									}}
								}
								return out, nil
							case *ecs.DescribeServicesInput:
								return describeServicesOutput(primary), nil
							default:
								return nil, fmt.Errorf("unexpected request %T", input)
							}
						})
						gotErr = app.ConfirmDeployment(t.Context(), target, startedAt)
					}

					wantErr := rolledBack || (until == "deployed" && status == types.ServiceDeploymentStatusStopped)
					if wantErr && gotErr == nil {
						t.Error("deploy must fail, but succeeded")
					}
					if !wantErr && gotErr != nil {
						t.Errorf("deploy must succeed, but failed: %v", gotErr)
					}
				})
			}
		}
	}
}

// Only the latest service deployment created by the command decides the result.
func TestConfirmDeploymentLatest(t *testing.T) {
	startedAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	brief := func(name string, status types.ServiceDeploymentStatus, createdAt time.Time) types.ServiceDeploymentBrief {
		return types.ServiceDeploymentBrief{
			ServiceDeploymentArn: aws.String("arn:aws:ecs:ap-northeast-1:123456789012:service-deployment/default/test/" + name),
			Status:               status,
			CreatedAt:            aws.Time(createdAt),
		}
	}
	tests := []struct {
		name        string
		deployments []types.ServiceDeploymentBrief
		wantErr     bool
	}{
		{
			name: "a deployment rolled back before the command is ignored",
			deployments: []types.ServiceDeploymentBrief{
				brief("old", types.ServiceDeploymentStatusRollbackSuccessful, startedAt.Add(-time.Hour)),
			},
		},
		{
			name: "the latest one is rolled back",
			deployments: []types.ServiceDeploymentBrief{
				brief("first", types.ServiceDeploymentStatusSuccessful, startedAt.Add(time.Second)),
				brief("second", types.ServiceDeploymentStatusRollbackSuccessful, startedAt.Add(2*time.Second)),
			},
			wantErr: true,
		},
		{
			name: "the latest one is successful",
			deployments: []types.ServiceDeploymentBrief{
				brief("second", types.ServiceDeploymentStatusSuccessful, startedAt.Add(2*time.Second)),
				brief("first", types.ServiceDeploymentStatusRollbackSuccessful, startedAt.Add(time.Second)),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newWaitTestApp(t, func(input any) (any, error) {
				switch input.(type) {
				case *ecs.ListServiceDeploymentsInput:
					return &ecs.ListServiceDeploymentsOutput{ServiceDeployments: tt.deployments}, nil
				case *ecs.DescribeServicesInput:
					return describeServicesOutput(testOldTD), nil
				default:
					return nil, fmt.Errorf("unexpected request %T", input)
				}
			})
			err := app.ConfirmDeployment(t.Context(), testOldTD, startedAt)
			if tt.wantErr && err == nil {
				t.Error("expected an error")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

// A service deployment that has been found must not be treated as nothing to
// wait for when DescribeServiceDeployments does not return it: deploy
// regards ErrNotFound as success.
func TestWaitServiceDeploymentNotDescribed(t *testing.T) {
	ecspresso.SetServiceDeploymentPollInterval(t, time.Millisecond)
	app := newWaitTestApp(t, func(input any) (any, error) {
		switch input.(type) {
		case *ecs.DescribeServicesInput:
			return describeServicesOutput(testNewTD), nil
		case *ecs.DescribeServiceDeploymentsInput:
			return &ecs.DescribeServiceDeploymentsOutput{}, nil
		default:
			return nil, fmt.Errorf("unexpected request %T", input)
		}
	})
	err := app.WaitServiceDeployment(t.Context(), "arn:aws:ecs:ap-northeast-1:123456789012:service-deployment/default/test/new")
	if err == nil {
		t.Fatal("expected an error")
	}
	if errors.Is(err, ecspresso.ErrNotFound) {
		t.Errorf("the error must not be ErrNotFound: %v", err)
	}
}
