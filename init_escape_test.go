package ecspresso_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/google/go-cmp/cmp"
	"github.com/kayac/ecspresso/v3"
)

// values that the template engine would interpret if written as they are
var templateLikeValues = []string{
	"{{.ID}}",
	"{{ .Name }}/{{.ImageName}}",
	"{{{triple}}}",
	"{{{{",
	"}}",
	"{{- trim -}}",
	"{{ env `HOME` }}",
	"{{ \"quoted\" }}",
	"back`tick{{",
	"{{/* comment */}}",
	`back\slash {{ "\n" }}`,
}

func TestInitDefinitionRoundTrip(t *testing.T) {
	labels := map[string]string{}
	options := map[string]string{}
	var env []types.KeyValuePair
	for i, v := range templateLikeValues {
		labels[v] = v
		options[v] = v
		env = append(env, types.KeyValuePair{Name: aws.String(v), Value: aws.String(templateLikeValues[len(templateLikeValues)-1-i])})
	}
	td := &ecspresso.TaskDefinitionInput{
		Family: aws.String("test"),
		ContainerDefinitions: []types.ContainerDefinition{
			{
				Name:         aws.String("app"),
				Image:        aws.String("nginx:{{.Tag}}"),
				DockerLabels: labels,
				Environment:  env,
				LogConfiguration: &types.LogConfiguration{
					LogDriver: types.LogDriverAwsfirelens,
					Options:   options,
				},
			},
		},
	}
	var tags []types.Tag
	for _, v := range templateLikeValues {
		tags = append(tags, types.Tag{Key: aws.String(v), Value: aws.String(v)})
	}
	sv := &ecspresso.Service{}
	sv.Tags = tags

	for _, jsonnet := range []bool{false, true} {
		ext := ".json"
		if jsonnet {
			ext = ".jsonnet"
		}
		t.Run(ext, func(t *testing.T) {
			ctx := t.Context()
			app, err := ecspresso.New(ctx, &ecspresso.CLIOptions{ConfigFilePath: "tests/td-config.yml"})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()

			tdPath := filepath.Join(dir, "td"+ext)
			writeInitDefinition(t, td, tdPath, jsonnet)
			gotTD, err := app.LoadTaskDefinition(tdPath)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(ecspresso.MustMarshalJSONStringForAPI(td), ecspresso.MustMarshalJSONStringForAPI(gotTD)); diff != "" {
				t.Errorf("task definition mismatch (-want +got):\n%s", diff)
			}

			svPath := filepath.Join(dir, "sv"+ext)
			writeInitDefinition(t, sv, svPath, jsonnet)
			gotSV, err := app.LoadServiceDefinition(svPath)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tags, gotSV.Tags, cmp.Comparer(func(a, b types.Tag) bool {
				return aws.ToString(a.Key) == aws.ToString(b.Key) && aws.ToString(a.Value) == aws.ToString(b.Value)
			})); diff != "" {
				t.Errorf("service tags mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func writeInitDefinition(t *testing.T, v any, path string, jsonnet bool) {
	t.Helper()
	b, err := ecspresso.MarshalJSONForAPI(v)
	if err != nil {
		t.Fatal(err)
	}
	b, err = ecspresso.FormatInitDefinition(b, path, jsonnet)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
