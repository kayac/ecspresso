package ecspresso_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/kayac/ecspresso/v3"
)

// A value returned by a Jsonnet native function is not rendered as a
// template, while a template written in the Jsonnet file still is.
func TestJsonnetNativeFuncResultIsNotTemplate(t *testing.T) {
	const injected = "{{ must_env `SECRET` }}/{{{{.ID}}"
	t.Setenv("AWS_REGION", "ap-northeast-1")
	t.Setenv("SECRET", "s3cr3t")
	t.Setenv("INJECTED", injected)

	dir := t.TempDir()
	files := map[string]string{
		"terraform.tfstate": `{
  "version": 4,
  "outputs": {
    "injected": {"value": "{{ must_env ` + "`SECRET`" + ` }}/{{{{.ID}}", "type": "string"}
  },
  "resources": []
}`,
		"config.jsonnet": `
local tfstate = std.native('tfstate');
{
  region: 'ap-northeast-1',
  cluster: std.native('must_env')('INJECTED'),
  service: tfstate('output.injected'),
  task_definition: 'td.jsonnet',
  plugins: [{ name: 'tfstate', config: { path: 'terraform.tfstate' } }],
}
`,
		"td.jsonnet": `
local tfstate = std.native('tfstate');
{
  family: 'test',
  containerDefinitions: [{
    name: 'app',
    image: 'nginx',
    environment: [
      { name: 'ENV', value: std.native('env')('INJECTED', '') },
      { name: 'MUST_ENV', value: std.native('must_env')('INJECTED') },
      { name: 'TFSTATE', value: tfstate('output.injected') },
      { name: 'TEMPLATE', value: '{{ must_env ` + "`SECRET`" + ` }}' },
    ],
    dockerLabels: std.parseJson(std.native('env')('LABELS', '{}')),
  }],
}
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LABELS", `{"{{.Key}}": "{{.Value}}"}`)

	app, err := ecspresso.New(t.Context(), &ecspresso.CLIOptions{
		ConfigFilePath: filepath.Join(dir, "config.jsonnet"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := app.Config().Cluster; got != injected {
		t.Errorf("cluster = %q, want %q", got, injected)
	}
	if got := app.Config().Service; got != injected {
		t.Errorf("service = %q, want %q", got, injected)
	}

	td, err := app.LoadTaskDefinition(filepath.Join(dir, "td.jsonnet"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, kv := range td.ContainerDefinitions[0].Environment {
		got[*kv.Name] = *kv.Value
	}
	want := map[string]string{
		"ENV":      injected,
		"MUST_ENV": injected,
		"TFSTATE":  injected,
		"TEMPLATE": "s3cr3t",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("environment mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]string{"{{.Key}}": "{{.Value}}"}, td.ContainerDefinitions[0].DockerLabels); diff != "" {
		t.Errorf("dockerLabels mismatch (-want +got):\n%s", diff)
	}
}
