# ecspresso v4 plan

Tracking list of breaking changes planned for ecspresso v4. A change that can warn users in advance does so in a v3 release first.

## Status

No v4 branch has been cut, and no release is scheduled. The items below are planned, not started.

## Breaking changes

### Do not render Jsonnet output as a template

ecspresso evaluates a Jsonnet file (a configuration file or a definition file) and then renders its output JSON as a Go template. So a template written in a Jsonnet string works:

```jsonnet
{
  image: 'nginx:{{ must_env `IMAGE_TAG` }}',
}
```

Applying the two languages in turn renders data as a template as well. A value returned by a Jsonnet native function (e.g. an SSM parameter) ran as a template action, which could expand the environment variables of the machine running ecspresso (#1179). v3 escapes `{{` in the results of native functions (#1184), and `ecspresso init --jsonnet` escapes `{{` in the values read from AWS (#1182). v4 removes the cause instead.

- v3 (a minor release): warn when the output of a Jsonnet file renders a template action, and recommend the Jsonnet native functions. The warning also covers the escapes that `ecspresso init --jsonnet` wrote (``{{`{{`}}``), as they are kept as they are in v4. How to tell them from the escapes of native function results is decided in the implementation.
- v4: parse the output of a Jsonnet file as JSON, without rendering it as a template. Use the native functions instead.

  ```jsonnet
  local must_env = std.native('must_env');
  {
    image: 'nginx:' + must_env('IMAGE_TAG'),
  }
  ```

- Remove the escapes that become unnecessary:
  - `templateSafeNativeFunction` in `jsonnet.go` and its use in `config.go` (#1184).
  - The escape of `ecspresso init --jsonnet` output (#1182). The JSON output keeps it, as JSON files are still rendered as templates.
- Rewrite the fixtures that use templates in Jsonnet (`tests/terraform/*.jsonnet`, `tests/ci/*.jsonnet`).
- Update the Template syntax and Jsonnet sections of README, and write the migration guide (`docs/v3-v4.md`).
