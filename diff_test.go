package ecspresso_test

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/fatih/color"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/kayac/ecspresso/v3"
)

var testSuiteToNumberCPU = [][]string{
	{"256", "256"},
	{"0.25 vCPU", "256"},
	{"0.5vcpu", "512"},
	{"4 vcpu", "4096"},
}

var testSuiteToNumberMemory = [][]string{
	{"512", "512"},
	{"0.5 GB", "512"},
	{"4GB", "4096"},
}

func TestToNumberCPU(t *testing.T) {
	for _, s := range testSuiteToNumberCPU {
		cpu := ecspresso.ToNumberCPU(s[0])
		if aws.ToString(cpu) != s[1] {
			t.Errorf("unexpected vcpu conversion %s => %s expected %s", s[0], *cpu, s[1])
		}
	}
}

func TestToNumberMemory(t *testing.T) {
	for _, s := range testSuiteToNumberMemory {
		cpu := ecspresso.ToNumberMemory(s[0])
		if aws.ToString(cpu) != s[1] {
			t.Errorf("unexpected memory conversion %s => %s expected %s", s[0], *cpu, s[1])
		}
	}
}

var testTaskDefinition1 = &ecspresso.TaskDefinitionInput{
	Cpu:    aws.String("0.25 vCPU"),
	Memory: aws.String("1 GB"),
	ContainerDefinitions: []types.ContainerDefinition{
		{
			Name:  aws.String("app"),
			Image: aws.String("debian:buster"),
			Environment: []types.KeyValuePair{
				{
					Name:  aws.String("TZ"),
					Value: aws.String("UTC"),
				},
				{
					Name:  aws.String("LANG"),
					Value: aws.String("en_US"),
				},
			},
		},
		{
			Cpu:   0,
			Name:  aws.String("web"),
			Image: aws.String("nginx:latest"),
		},
	},
	ProxyConfiguration: &types.ProxyConfiguration{
		ContainerName: aws.String("envoy"),
		Properties: []types.KeyValuePair{
			{
				Name:  aws.String("ProxyIngressPort"),
				Value: aws.String("15000"),
			},
			{
				Name:  aws.String("ProxyEgressPort"),
				Value: aws.String("15001"),
			},
		},
	},
	Tags: []types.Tag{
		{
			Key:   aws.String("AppVersion"),
			Value: aws.String("v1"),
		}, {
			Key:   aws.String("Environment"),
			Value: aws.String("Dev"),
		},
	},
}

var testTaskDefinition2 = &ecspresso.TaskDefinitionInput{
	Cpu:    aws.String("256"),
	Memory: aws.String("1024"),
	ContainerDefinitions: []types.ContainerDefinition{
		{
			Name:  aws.String("web"),
			Image: aws.String("nginx:latest"),
		},
		{
			Name:  aws.String("app"),
			Image: aws.String("debian:buster"),
			Environment: []types.KeyValuePair{
				{
					Name:  aws.String("LANG"),
					Value: aws.String("en_US"),
				},
				{
					Name:  aws.String("TZ"),
					Value: aws.String("UTC"),
				},
			},
		},
	},
	Volumes: []types.Volume{},
	ProxyConfiguration: &types.ProxyConfiguration{
		ContainerName: aws.String("envoy"),
		Properties: []types.KeyValuePair{
			{
				Name:  aws.String("ProxyEgressPort"),
				Value: aws.String("15001"),
			},
			{
				Name:  aws.String("ProxyIngressPort"),
				Value: aws.String("15000"),
			},
		},
	},
	Tags: []types.Tag{
		{
			Key:   aws.String("Environment"),
			Value: aws.String("Dev"),
		}, {
			Key:   aws.String("AppVersion"),
			Value: aws.String("v1"),
		},
	},
}

func TestTaskDefinitionDiffer(t *testing.T) {
	ecspresso.SortTaskDefinition(testTaskDefinition1)
	ecspresso.SortTaskDefinition(testTaskDefinition2)
	td1, _ := ecspresso.MarshalJSONForAPI(testTaskDefinition1)
	td2, _ := ecspresso.MarshalJSONForAPI(testTaskDefinition2)
	if diff := cmp.Diff(td1, td2); diff != "" {
		t.Error("failed to sortTaskDefinitionForDiff", diff)
		t.Log(string(td1))
		t.Log(string(td2))
	}
}

var testServiceDefinition1 = &ecspresso.Service{
	LaunchType: types.LaunchTypeFargate,
	NetworkConfiguration: &types.NetworkConfiguration{
		AwsvpcConfiguration: &types.AwsVpcConfiguration{
			Subnets: []string{
				"subnet-876543210",
				"subnet-012345678",
			},
			SecurityGroups: []string{
				"sg-99999999",
				"sg-11111111",
			},
		},
	},
	Tags: []types.Tag{
		{
			Key:   aws.String("Environment"),
			Value: aws.String("Dev"),
		},
	},
}

var testServiceDefinition2 = &ecspresso.Service{
	DeploymentConfiguration: &types.DeploymentConfiguration{
		MaximumPercent:        aws.Int32(200),
		MinimumHealthyPercent: aws.Int32(100),
	},
	NetworkConfiguration: &types.NetworkConfiguration{
		AwsvpcConfiguration: &types.AwsVpcConfiguration{
			Subnets: []string{
				"subnet-012345678",
				"subnet-876543210",
			},
			SecurityGroups: []string{
				"sg-11111111",
				"sg-99999999",
			},
			AssignPublicIp: types.AssignPublicIpDisabled,
		},
	},
	LaunchType:         types.LaunchTypeFargate,
	PlatformVersion:    aws.String("LATEST"),
	SchedulingStrategy: types.SchedulingStrategyReplica,
	Tags: []types.Tag{
		{
			Key:   aws.String("Environment"),
			Value: aws.String("Dev"),
		},
	},
}

func TestServiceDefinitionDiffer(t *testing.T) {
	sv1 := ecspresso.ServiceDefinitionForDiff(testServiceDefinition1)
	sv2 := ecspresso.ServiceDefinitionForDiff(testServiceDefinition2)
	sv1Bytes, _ := ecspresso.MarshalJSONForAPI(sv1)
	sv2Bytes, _ := ecspresso.MarshalJSONForAPI(sv2)
	if diff := cmp.Diff(sv1Bytes, sv2Bytes); diff != "" {
		t.Error("failed to SortTaskDefinitionForDiff", diff)
	}
}

var testServiceDefinitionNoDesiredCount = &ecspresso.Service{
	LaunchType:   types.LaunchTypeFargate,
	DesiredCount: nil,
}

var testServiceDefinitionHasDesiredCount = &ecspresso.Service{
	LaunchType:   types.LaunchTypeFargate,
	DesiredCount: new(int32(2)),
}

func TestDiffServices(t *testing.T) {
	ctx := t.Context()
	b := new(bytes.Buffer)
	opt := &ecspresso.DiffOption{}
	opt.SetWriter(b)
	color.NoColor = true

	t.Run("when local.DesiredCount is nil, ignore diff of DesiredCount", func(t *testing.T) {
		b.Reset()
		diff, err := ecspresso.DiffServices(
			ctx,
			testServiceDefinitionNoDesiredCount,
			testServiceDefinitionHasDesiredCount,
			"file", opt,
		)
		if err != nil {
			t.Error(err)
		}
		if diff {
			t.Errorf("unexpected differ: %t", diff)
		}
		if ds := b.String(); ds != "" {
			t.Errorf("unexpected diff: %s", ds)
		}
	})
	t.Run("when local.DesiredCount is not nil, detect diff of DesiredCount.", func(t *testing.T) {
		b.Reset()
		diff, err := ecspresso.DiffServices(
			ctx,
			testServiceDefinitionHasDesiredCount,
			testServiceDefinitionNoDesiredCount,
			"file", opt,
		)
		if err != nil {
			t.Error(err)
		}
		if !diff {
			t.Errorf("unexpected differ: %t", diff)
		}
		if ds := b.String(); ds == "" {
			t.Errorf("unexpected diff: %s", ds)
		}
	})

	t.Run("remote service is nil", func(t *testing.T) {
		b.Reset()
		diff, err := ecspresso.DiffServices(
			ctx,
			testServiceDefinitionNoDesiredCount,
			nil,
			"file", opt,
		)
		if err != nil {
			t.Error(err)
		}
		if !diff {
			t.Errorf("unexpected differ: %t", diff)
		}
		ds := b.String()
		if ds == "" {
			t.Errorf("unexpected diff: %s", ds)
		}
		minusDiffs := 0
		for line := range strings.SplitSeq(ds, "\n") {
			if strings.HasPrefix(line, "-") {
				minusDiffs++
			}
		}
		if minusDiffs != 1 { // The first line is "---"
			t.Errorf("unexpected diff. has many minus diffs: %s", ds)
		}
	})

	t.Run("when local.DeploymentConfiguration.MaximumPercent is nil, filled with default and no diff", func(t *testing.T) {
		b.Reset()
		local := &ecspresso.Service{
			DeploymentConfiguration: &types.DeploymentConfiguration{
				MinimumHealthyPercent: aws.Int32(100),
				Strategy:              types.DeploymentStrategyRolling,
			},
			SchedulingStrategy: types.SchedulingStrategyReplica,
		}
		remote := &ecspresso.Service{
			DeploymentConfiguration: &types.DeploymentConfiguration{
				MaximumPercent:        aws.Int32(200),
				MinimumHealthyPercent: aws.Int32(100),
				Strategy:              types.DeploymentStrategyRolling,
			},
			SchedulingStrategy: types.SchedulingStrategyReplica,
		}
		diff, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if diff {
			t.Fatalf("unexpected diff: %s", b.String())
		}
		if ds := b.String(); ds != "" {
			t.Fatalf("unexpected diff output: %s", ds)
		}
	})

	t.Run("when local.DeploymentConfiguration.MinimumHealthyPercent is nil, filled with default and no diff", func(t *testing.T) {
		b.Reset()
		local := &ecspresso.Service{
			DeploymentConfiguration: &types.DeploymentConfiguration{
				MaximumPercent: aws.Int32(200),
				Strategy:       types.DeploymentStrategyRolling,
			},
			SchedulingStrategy: types.SchedulingStrategyReplica,
		}
		remote := &ecspresso.Service{
			DeploymentConfiguration: &types.DeploymentConfiguration{
				MaximumPercent:        aws.Int32(200),
				MinimumHealthyPercent: aws.Int32(100),
				Strategy:              types.DeploymentStrategyRolling,
			},
			SchedulingStrategy: types.SchedulingStrategyReplica,
		}
		diff, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if diff {
			t.Fatalf("unexpected diff: %s", b.String())
		}
		if ds := b.String(); ds != "" {
			t.Fatalf("unexpected diff output: %s", ds)
		}
	})
}

func TestDiffServicesCodeDeployTargetGroupArn(t *testing.T) {
	ctx := t.Context()
	b := new(bytes.Buffer)
	opt := &ecspresso.DiffOption{}
	opt.SetWriter(b)
	color.NoColor = true

	t.Run("CodeDeploy service ignores targetGroupArn diff", func(t *testing.T) {
		b.Reset()
		local := &ecspresso.Service{
			DeploymentController: &types.DeploymentController{
				Type: types.DeploymentControllerTypeCodeDeploy,
			},
			LoadBalancers: []types.LoadBalancer{
				{
					ContainerName:  aws.String("app"),
					ContainerPort:  aws.Int32(8080),
					TargetGroupArn: aws.String("arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/green/1234567890123456"),
				},
			},
		}
		remote := &ecspresso.Service{
			DeploymentController: &types.DeploymentController{
				Type: types.DeploymentControllerTypeCodeDeploy,
			},
			LoadBalancers: []types.LoadBalancer{
				{
					ContainerName:  aws.String("app"),
					ContainerPort:  aws.Int32(8080),
					TargetGroupArn: aws.String("arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/blue/6543210987654321"),
				},
			},
		}
		diff, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if diff {
			t.Fatalf("unexpected diff for CodeDeploy service: %s", b.String())
		}
	})

	t.Run("ECS service detects targetGroupArn diff", func(t *testing.T) {
		b.Reset()
		local := &ecspresso.Service{
			DeploymentController: &types.DeploymentController{
				Type: types.DeploymentControllerTypeEcs,
			},
			LoadBalancers: []types.LoadBalancer{
				{
					ContainerName:  aws.String("app"),
					ContainerPort:  aws.Int32(8080),
					TargetGroupArn: aws.String("arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/green/1234567890123456"),
				},
			},
		}
		remote := &ecspresso.Service{
			DeploymentController: &types.DeploymentController{
				Type: types.DeploymentControllerTypeEcs,
			},
			LoadBalancers: []types.LoadBalancer{
				{
					ContainerName:  aws.String("app"),
					ContainerPort:  aws.Int32(8080),
					TargetGroupArn: aws.String("arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/blue/6543210987654321"),
				},
			},
		}
		diff, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if !diff {
			t.Fatal("expected diff for ECS service with different targetGroupArn")
		}
		if ds := b.String(); !strings.Contains(ds, "targetGroupArn") {
			t.Fatalf("expected diff to contain targetGroupArn: %s", ds)
		}
	})
}

func TestDiffJsonnet(t *testing.T) {
	ctx := t.Context()
	b := new(bytes.Buffer)
	opt := &ecspresso.DiffOption{Jsonnet: true}
	opt.SetWriter(b)
	color.NoColor = true

	t.Run("jsonnet diff for task defs with difference", func(t *testing.T) {
		b.Reset()
		local := &ecspresso.TaskDefinitionInput{
			Cpu:    aws.String("256"),
			Memory: aws.String("512"),
			ContainerDefinitions: []types.ContainerDefinition{
				{
					Name:  aws.String("app"),
					Image: aws.String("nginx:latest"),
				},
			},
		}
		remote := &ecspresso.TaskDefinitionInput{
			Cpu:    aws.String("256"),
			Memory: aws.String("1024"),
			ContainerDefinitions: []types.ContainerDefinition{
				{
					Name:  aws.String("app"),
					Image: aws.String("nginx:stable"),
				},
			},
		}
		diff, err := ecspresso.DiffTaskDefs(ctx, local, remote, "local.jsonnet", "remote", opt)
		if err != nil {
			t.Fatal(err)
		}
		if !diff {
			t.Fatal("expected diff")
		}
		ds := b.String()
		// jsonnet format uses unquoted keys
		if strings.Contains(ds, `"memory"`) {
			t.Errorf("expected jsonnet format (unquoted keys), got JSON: %s", ds)
		}
		if !strings.Contains(ds, "memory:") {
			t.Errorf("expected jsonnet format with 'memory:' key: %s", ds)
		}
	})

	t.Run("jsonnet diff for same task defs shows no diff", func(t *testing.T) {
		b.Reset()
		td := &ecspresso.TaskDefinitionInput{
			Cpu:    aws.String("256"),
			Memory: aws.String("512"),
		}
		diff, err := ecspresso.DiffTaskDefs(ctx, td, td, "local.jsonnet", "remote", opt)
		if err != nil {
			t.Fatal(err)
		}
		if diff {
			t.Fatalf("unexpected diff: %s", b.String())
		}
	})
}

func TestDiffWithoutService(t *testing.T) {
	ctx := t.Context()
	color.NoColor = true

	localSv := &ecspresso.Service{
		LaunchType: types.LaunchTypeFargate,
		NetworkConfiguration: &types.NetworkConfiguration{
			AwsvpcConfiguration: &types.AwsVpcConfiguration{
				Subnets:        []string{"subnet-111"},
				SecurityGroups: []string{"sg-111"},
			},
		},
	}
	remoteSv := &ecspresso.Service{
		LaunchType: types.LaunchTypeFargate,
		NetworkConfiguration: &types.NetworkConfiguration{
			AwsvpcConfiguration: &types.AwsVpcConfiguration{
				Subnets:        []string{"subnet-222"},
				SecurityGroups: []string{"sg-222"},
			},
		},
	}

	t.Run("WithService=true shows service diff", func(t *testing.T) {
		b := new(bytes.Buffer)
		opt := &ecspresso.DiffOption{WithService: true}
		opt.SetWriter(b)

		diff, err := ecspresso.DiffServices(ctx, localSv, remoteSv, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if !diff {
			t.Fatal("expected diff when WithService is true")
		}
		if b.String() == "" {
			t.Fatal("expected non-empty diff output")
		}
	})

	t.Run("WithService=false produces only task def diff", func(t *testing.T) {
		b := new(bytes.Buffer)
		opt := &ecspresso.DiffOption{WithService: false}
		opt.SetWriter(b)

		localTd := &ecspresso.TaskDefinitionInput{
			Cpu:    aws.String("256"),
			Memory: aws.String("512"),
			ContainerDefinitions: []types.ContainerDefinition{
				{Name: aws.String("app"), Image: aws.String("nginx:latest")},
			},
		}
		remoteTd := &ecspresso.TaskDefinitionInput{
			Cpu:    aws.String("256"),
			Memory: aws.String("1024"),
			ContainerDefinitions: []types.ContainerDefinition{
				{Name: aws.String("app"), Image: aws.String("nginx:stable")},
			},
		}

		// Simulate Diff method: when WithService=false, skip service diff
		serviceName := "my-service"
		if serviceName != "" && opt.WithService {
			// This block should NOT execute
			if _, err := ecspresso.DiffServices(ctx, localSv, remoteSv, "file", opt); err != nil {
				t.Fatal(err)
			}
		}
		// Task def diff always runs
		diff, err := ecspresso.DiffTaskDefs(ctx, localTd, remoteTd, "local", "remote", opt)
		if err != nil {
			t.Fatal(err)
		}
		if !diff {
			t.Fatal("expected task def diff")
		}
		output := b.String()
		// Should contain task def changes but no service subnet/sg changes
		if strings.Contains(output, "subnet") {
			t.Errorf("expected no service diff in output, got: %s", output)
		}
		if !strings.Contains(output, "memory") {
			t.Errorf("expected task def diff with memory change, got: %s", output)
		}
	})

	t.Run("WithService=true produces both service and task def diff", func(t *testing.T) {
		b := new(bytes.Buffer)
		opt := &ecspresso.DiffOption{WithService: true}
		opt.SetWriter(b)

		localTd := &ecspresso.TaskDefinitionInput{
			Cpu:    aws.String("256"),
			Memory: aws.String("512"),
			ContainerDefinitions: []types.ContainerDefinition{
				{Name: aws.String("app"), Image: aws.String("nginx:latest")},
			},
		}
		remoteTd := &ecspresso.TaskDefinitionInput{
			Cpu:    aws.String("256"),
			Memory: aws.String("1024"),
			ContainerDefinitions: []types.ContainerDefinition{
				{Name: aws.String("app"), Image: aws.String("nginx:stable")},
			},
		}

		// Simulate Diff method: when WithService=true, run service diff
		serviceName := "my-service"
		if serviceName != "" && opt.WithService {
			if _, err := ecspresso.DiffServices(ctx, localSv, remoteSv, "file", opt); err != nil {
				t.Fatal(err)
			}
		}
		// Task def diff always runs
		diff, err := ecspresso.DiffTaskDefs(ctx, localTd, remoteTd, "local", "remote", opt)
		if err != nil {
			t.Fatal(err)
		}
		if !diff {
			t.Fatal("expected task def diff")
		}
		output := b.String()
		// Should contain both service and task def changes
		if !strings.Contains(output, "subnet") {
			t.Errorf("expected service diff with subnet change, got: %s", output)
		}
		if !strings.Contains(output, "memory") {
			t.Errorf("expected task def diff with memory change, got: %s", output)
		}
	})
}

func TestDiffTaskDefs(t *testing.T) {
	ctx := t.Context()
	b := new(bytes.Buffer)
	opt := &ecspresso.DiffOption{}
	opt.SetWriter(b)
	color.NoColor = true

	t.Run("diff task defs same actually", func(t *testing.T) {
		b.Reset()
		diff, err := ecspresso.DiffTaskDefs(
			ctx,
			testTaskDefinition1,
			testTaskDefinition2,
			"file", "remote", opt,
		)
		if err != nil {
			t.Error(err)
		}
		if diff {
			t.Errorf("unexpected differ: %t", diff)
		}
		if ds := b.String(); ds != "" {
			t.Errorf("unexpected diff: %s", ds)
		}
	})

	t.Run("diff task defs remote nil", func(t *testing.T) {
		b.Reset()
		diff, err := ecspresso.DiffTaskDefs(
			ctx,
			testTaskDefinition1,
			nil,
			"file", "", opt,
		)
		if err != nil {
			t.Error(err)
		}
		if !diff {
			t.Errorf("unexpected differ: %t", diff)
		}
		ds := b.String()
		if ds == "" {
			t.Errorf("unexpected diff: %s", ds)
		}
		minusDiffs := 0
		for line := range strings.SplitSeq(ds, "\n") {
			if strings.HasPrefix(line, "-") {
				minusDiffs++
			}
		}
		if minusDiffs != 1 { // The first line is "---"
			t.Errorf("unexpected diff. has many minus diffs: %s", ds)
		}
	})
}

func TestDiffServicesMonitoring(t *testing.T) {
	ctx := t.Context()
	b := new(bytes.Buffer)
	opt := &ecspresso.DiffOption{}
	opt.SetWriter(b)
	color.NoColor = true

	monitoring := &types.MonitoringConfiguration{
		MetricConfigurations: []types.MetricConfiguration{
			{
				MetricNames:       []string{"CPUUtilization", "MemoryUtilization"},
				ResolutionSeconds: aws.Int32(20),
			},
		},
	}

	t.Run("monitoring added", func(t *testing.T) {
		b.Reset()
		local := &ecspresso.Service{
			LaunchType: types.LaunchTypeFargate,
			Monitoring: monitoring,
		}
		remote := &ecspresso.Service{
			LaunchType: types.LaunchTypeFargate,
		}
		diff, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if !diff {
			t.Fatal("expected diff but got none")
		}
		ds := b.String()
		if !strings.Contains(ds, "monitoring") {
			t.Errorf("expected diff to contain 'monitoring', got: %s", ds)
		}
	})

	t.Run("monitoring same", func(t *testing.T) {
		b.Reset()
		local := &ecspresso.Service{
			LaunchType: types.LaunchTypeFargate,
			Monitoring: monitoring,
		}
		remote := &ecspresso.Service{
			LaunchType: types.LaunchTypeFargate,
			Monitoring: &types.MonitoringConfiguration{
				MetricConfigurations: []types.MetricConfiguration{
					{
						MetricNames:       []string{"CPUUtilization", "MemoryUtilization"},
						ResolutionSeconds: aws.Int32(20),
					},
				},
			},
		}
		diff, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if diff {
			t.Fatalf("unexpected diff: %s", b.String())
		}
	})
}

// DescribeServices fills deploymentCircuitBreaker, earlySuccessCriteria and
// lifecycleHooks with default values that a service definition usually
// omits, so they must not be reported as differences.
func TestDiffServicesDeploymentConfigurationDefaults(t *testing.T) {
	ctx := t.Context()
	color.NoColor = true
	local := &ecspresso.Service{
		DeploymentConfiguration: &types.DeploymentConfiguration{
			DeploymentCircuitBreaker: &types.DeploymentCircuitBreaker{
				Enable:   false,
				Rollback: false,
			},
			EarlySuccessCriteria: &types.DeploymentEarlySuccessCriteria{
				Enable: false,
			},
			LifecycleHooks: []types.DeploymentLifecycleHook{
				{
					HookTargetArn:   aws.String("arn:aws:lambda:ap-northeast-1:123456789012:function:hook"),
					RoleArn:         aws.String("arn:aws:iam::123456789012:role/ECSServiceRole"),
					LifecycleStages: []types.DeploymentLifecycleHookStage{types.DeploymentLifecycleHookStagePostScaleUp},
				},
				{
					TargetType:      types.DeploymentLifecycleHookTargetTypePause,
					LifecycleStages: []types.DeploymentLifecycleHookStage{types.DeploymentLifecycleHookStagePostTestTrafficShift},
					TimeoutConfiguration: &types.DeploymentLifecycleHookTimeoutConfiguration{
						TimeoutInMinutes: aws.Int32(30),
					},
				},
			},
		},
	}
	remote := &ecspresso.Service{
		DeploymentConfiguration: &types.DeploymentConfiguration{
			DeploymentCircuitBreaker: &types.DeploymentCircuitBreaker{
				Enable:             false,
				Rollback:           false,
				ResetOnHealthyTask: aws.Bool(true),
				ThresholdConfiguration: &types.ThresholdConfiguration{
					Type:  types.ThresholdTypeBoundedPercent,
					Value: 50,
				},
			},
			EarlySuccessCriteria: &types.DeploymentEarlySuccessCriteria{
				Enable:                       false,
				HealthyPercent:               aws.Int32(100),
				SourceServiceRevisionCleanup: types.ServiceRevisionCleanupBlocking,
			},
			LifecycleHooks: []types.DeploymentLifecycleHook{
				{
					TargetType:      types.DeploymentLifecycleHookTargetTypeAwsLambda,
					HookTargetArn:   aws.String("arn:aws:lambda:ap-northeast-1:123456789012:function:hook"),
					RoleArn:         aws.String("arn:aws:iam::123456789012:role/ECSServiceRole"),
					LifecycleStages: []types.DeploymentLifecycleHookStage{types.DeploymentLifecycleHookStagePostScaleUp},
					TimeoutConfiguration: &types.DeploymentLifecycleHookTimeoutConfiguration{
						Action:           types.DeploymentLifecycleHookActionRollback,
						TimeoutInMinutes: aws.Int32(1440),
					},
				},
				{
					TargetType:      types.DeploymentLifecycleHookTargetTypePause,
					LifecycleStages: []types.DeploymentLifecycleHookStage{types.DeploymentLifecycleHookStagePostTestTrafficShift},
					TimeoutConfiguration: &types.DeploymentLifecycleHookTimeoutConfiguration{
						Action:           types.DeploymentLifecycleHookActionRollback,
						TimeoutInMinutes: aws.Int32(30),
					},
				},
			},
		},
	}

	t.Run("defaults are not reported", func(t *testing.T) {
		b := new(bytes.Buffer)
		opt := &ecspresso.DiffOption{}
		opt.SetWriter(b)
		diff, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if diff {
			t.Errorf("unexpected diff:\n%s", b.String())
		}
	})

	t.Run("explicit non-default values are reported", func(t *testing.T) {
		b := new(bytes.Buffer)
		opt := &ecspresso.DiffOption{}
		opt.SetWriter(b)
		local.DeploymentConfiguration.DeploymentCircuitBreaker.ResetOnHealthyTask = aws.Bool(false)
		local.DeploymentConfiguration.LifecycleHooks[0].TimeoutConfiguration = &types.DeploymentLifecycleHookTimeoutConfiguration{
			Action: types.DeploymentLifecycleHookActionContinue,
		}
		diff, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
		if err != nil {
			t.Fatal(err)
		}
		if !diff {
			t.Fatal("diff must be detected")
		}
		for _, want := range []string{`+      "resetOnHealthyTask": false`, `+          "action": "CONTINUE"`} {
			if !strings.Contains(b.String(), want) {
				t.Errorf("diff must contain %q:\n%s", want, b.String())
			}
		}
	})
}

func TestDiffServicesAvailabilityZoneRebalancing(t *testing.T) {
	ctx := t.Context()
	color.NoColor = true
	const (
		enabled  = types.AvailabilityZoneRebalancingEnabled
		disabled = types.AvailabilityZoneRebalancingDisabled
	)
	cases := []struct {
		name   string
		local  types.AvailabilityZoneRebalancing
		remote types.AvailabilityZoneRebalancing
		want   []string // lines in the diff. no diff when empty
	}{
		// UpdateService keeps the current value when it is omitted
		{name: "omitted in local, enabled in remote", local: "", remote: enabled},
		{name: "omitted in local, disabled in remote", local: "", remote: disabled},
		{name: "omitted in local, never set in remote", local: "", remote: ""},
		// a service that has never had the value is treated as DISABLED
		{name: "disabled in local, never set in remote", local: disabled, remote: ""},
		{name: "enabled in local, never set in remote", local: enabled, remote: "", want: []string{
			`-  "availabilityZoneRebalancing": "DISABLED",`,
			`+  "availabilityZoneRebalancing": "ENABLED",`,
		}},
		{name: "disabled in local, enabled in remote", local: disabled, remote: enabled, want: []string{
			`-  "availabilityZoneRebalancing": "ENABLED",`,
			`+  "availabilityZoneRebalancing": "DISABLED",`,
		}},
		{name: "same", local: enabled, remote: enabled},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := new(bytes.Buffer)
			opt := &ecspresso.DiffOption{}
			opt.SetWriter(b)
			local := &ecspresso.Service{AvailabilityZoneRebalancing: c.local}
			remote := &ecspresso.Service{AvailabilityZoneRebalancing: c.remote}
			differ, err := ecspresso.DiffServices(ctx, local, remote, "file", opt)
			if err != nil {
				t.Fatal(err)
			}
			if differ != (len(c.want) > 0) {
				t.Errorf("unexpected differ: %t\n%s", differ, b.String())
			}
			for _, line := range c.want {
				if !strings.Contains(b.String(), line) {
					t.Errorf("diff does not contain %q:\n%s", line, b.String())
				}
			}
			if local.AvailabilityZoneRebalancing != c.local {
				t.Errorf("local must not be modified: %q", local.AvailabilityZoneRebalancing)
			}
		})
	}

	t.Run("omitted in local, no remote", func(t *testing.T) {
		b := new(bytes.Buffer)
		opt := &ecspresso.DiffOption{}
		opt.SetWriter(b)
		if _, err := ecspresso.DiffServices(ctx, &ecspresso.Service{}, nil, "file", opt); err != nil {
			t.Fatal(err)
		}
		// the value is left to ECS. the diff must not show a value that is not sent.
		if want := `+  "availabilityZoneRebalancing": "",`; !strings.Contains(b.String(), want) {
			t.Errorf("diff does not contain %q:\n%s", want, b.String())
		}
	})
}

// nonZeroValue returns a non-zero value of the type for the fields of
// a task definition.
func nonZeroValue(t *testing.T, typ reflect.Type) reflect.Value {
	t.Helper()
	v := reflect.New(typ).Elem()
	switch typ.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(typ.Elem()))
	case reflect.Slice:
		v.Set(reflect.MakeSlice(typ, 1, 1))
	case reflect.String:
		v.SetString("x")
	default:
		t.Fatalf("unsupported kind %s. add it to nonZeroValue", typ.Kind())
	}
	return v
}

// TestTdToTaskDefinitionInputFields makes sure that all fields
// RegisterTaskDefinitionInput shares with types.TaskDefinition are copied.
// It fails when the SDK adds such a field.
func TestTdToTaskDefinitionInputFields(t *testing.T) {
	tdType := reflect.TypeFor[ecspresso.TaskDefinition]()
	inType := reflect.TypeFor[ecspresso.TaskDefinitionInput]()
	td := &ecspresso.TaskDefinition{}
	tdValue := reflect.ValueOf(td).Elem()
	var shared []string
	for _, f := range reflect.VisibleFields(inType) {
		if !f.IsExported() {
			continue
		}
		tf, ok := tdType.FieldByName(f.Name)
		if !ok {
			continue // input only (e.g. Tags)
		}
		if tf.Type != f.Type {
			t.Errorf("%s has different types: %s in the input, %s in the task definition", f.Name, f.Type, tf.Type)
			continue
		}
		tdValue.FieldByName(f.Name).Set(nonZeroValue(t, f.Type))
		shared = append(shared, f.Name)
	}
	if len(shared) == 0 {
		t.Fatal("no shared fields found")
	}
	in := ecspresso.TdToTaskDefinitionInput(td, nil)
	inValue := reflect.ValueOf(in).Elem()
	for _, name := range shared {
		got := inValue.FieldByName(name).Interface()
		want := tdValue.FieldByName(name).Interface()
		if diff := cmp.Diff(want, got, cmpopts.IgnoreUnexported(
			types.EphemeralStorage{}, types.RuntimePlatform{}, types.ProxyConfiguration{},
			types.TrustedExecutionConfiguration{}, types.ContainerDefinition{},
			types.InferenceAccelerator{}, types.TaskDefinitionPlacementConstraint{}, types.Volume{},
		)); diff != "" {
			t.Errorf("%s is not copied (-want +got):\n%s", name, diff)
		}
	}
}

func TestDiffTaskDefsEnableFaultInjection(t *testing.T) {
	ctx := t.Context()
	color.NoColor = true
	newLocal := func(enable *bool) *ecspresso.TaskDefinitionInput {
		return &ecspresso.TaskDefinitionInput{
			Family:               aws.String("test"),
			EnableFaultInjection: enable,
		}
	}
	newRemote := func(enable *bool) *ecspresso.TaskDefinitionInput {
		return ecspresso.TdToTaskDefinitionInput(&ecspresso.TaskDefinition{
			Family:               aws.String("test"),
			EnableFaultInjection: enable,
			// DescribeTaskDefinition may return empty lists
			InferenceAccelerators: []types.InferenceAccelerator{},
		}, nil)
	}
	tests := []struct {
		name     string
		local    *bool
		remote   *bool
		wantDiff string
	}{
		{name: "both enabled", local: aws.Bool(true), remote: aws.Bool(true)},
		{name: "both unset", local: nil, remote: nil},
		{name: "removed from the file", local: nil, remote: aws.Bool(true), wantDiff: `-  "enableFaultInjection": true`},
		{name: "added to the file", local: aws.Bool(true), remote: nil, wantDiff: `+  "enableFaultInjection": true`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := new(bytes.Buffer)
			opt := &ecspresso.DiffOption{}
			opt.SetWriter(b)
			changed, err := ecspresso.DiffTaskDefs(ctx, newLocal(tt.local), newRemote(tt.remote), "file", "remote", opt)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantDiff == "" {
				if changed {
					t.Errorf("unexpected diff: %s", b.String())
				}
				return
			}
			if !changed {
				t.Fatal("a diff is expected")
			}
			if !strings.Contains(b.String(), tt.wantDiff) {
				t.Errorf("unexpected diff: %s, want to contain %q", b.String(), tt.wantDiff)
			}
		})
	}
}
