# Security Policy

## Supported Versions

Security fixes are made for the latest release of ecspresso v3. Earlier major versions (v2 and before) do not receive security fixes.

## Reporting a Vulnerability

Please report a vulnerability privately via [GitHub's private vulnerability reporting](https://github.com/kayac/ecspresso/security/advisories/new). Do not open a public issue for it.

Please include the affected version, the steps to reproduce, and what an attacker gains. Read the threat model below first: a report about a case it excludes will be closed as not a vulnerability of ecspresso.

## Threat Model

ecspresso runs on an operator's machine or a CI runner with the operator's credentials, and deploys what the operator's workflow tells it to deploy. It reads its input from these sources:

- **Local input**: the configuration file and the definition files (including files imported from them), command-line arguments, and environment variables.
- **Remote sources the workflow trusts**: AWS APIs (ECS, SSM Parameter Store, Secrets Manager, CloudFormation, etc.), Terraform state, commands run by the `external` plugin, and the releases of ecspresso used by the installers (the GitHub Action and the CircleCI orb).

Local input is code. Anyone who can change it can make ecspresso do anything it can do with the operator's credentials, so it is not a vulnerability that ecspresso acts on it.

A remote source the workflow trusts decides what is deployed. Its values are inserted into the definitions as they are, by design (e.g. a template function returns a value without escaping it for JSON or YAML; use `json_escape` to escape it).

### Vulnerabilities

We treat the following as vulnerabilities of ecspresso, including the case where a remote source the workflow trusts is compromised:

- Execution of code chosen by an attacker on the machine running ecspresso.
- Disclosure of the credentials or secrets of the environment running ecspresso (e.g. AWS credentials, environment variables, local files) to someone who is not allowed to see them.

### Not vulnerabilities

The following are not vulnerabilities of ecspresso:

- Problems that occur only when a remote source the workflow trusts is compromised, and whose effect stays within what that source controls. For example, a modified SSM parameter changes the deployed task definition, including its structure, or a modified task definition in the AWS account is written by `ecspresso init`.
- Problems that require changing the local input.
- A compromised release of ecspresso itself. The installers verify the checksum of the downloaded archive, which detects a corrupted or altered download, not a release published by an attacker.
