---
title: Contributing
weight: 10
aliases: ["/development.md"]
---

Enter the locked development environment and install the Git hooks:

```shell
devbox shell
task hooks:install
task --list
```

The repository uses `prek.toml` for native file checks and Task commands for Go,
Helm, and documentation checks. CI runs the same commands through Devbox.
Run `task hooks:check` to check all tracked files.

The whitespace hooks automatically fix missing final newlines and trailing spaces.
When a hook changes files, review and re-stage those changes, then rerun the hooks
or commit. Use `task lint:files` for the read-only file checks used in CI.

Getting started locally is pretty easy. You can execute:

```shell
task e2e:build
```

This installs the required operators and SOPS Operator in a [KinD Cluster](https://kind.sigs.k8s.io/). Devbox provides the pinned tool versions. Docker must be running.

If you wish to test against a specific Kubernetes version, you can pass that via variable:

```shell
KIND_NODE_IMAGE="kindest/node:v1.35.0" task e2e:build
```

When you want to quickly develop, you can scale down the operator within the cluster:

```shell
kubectl scale deploy sops-operator --replicas=0 -n sops-operator
```

And then execute the binary:

```shell
task run -- -zap-log-level=10
```

You might need to first export the Kubeconfig for the cluster (If you are using multiple clusters at the same time):

```shell
kind get kubeconfig --name sops-operator  > /tmp/sops-operator
export KUBECONFIG="/tmp/sops-operator"
```

## Testing

When you are done with the development run the following commands.

For linting

```shell
task lint
```

For unit tests (including Docker-backed AWS KMS and Vault fixtures):

```shell
task test
```

For end-to-end testing against the development Kind cluster:

```shell
task e2e:exec
```

## Helm Chart

When making changes to the Helm-Chart, Update the documentation by running:

```shell
task helm:docs
```

Linting and Testing the chart:

```shell
task helm:lint
task helm:test
```

## Performance

Use [PProf](https://book.kubebuilder.io/reference/pprof-tutorial) for profiling:

```shell
curl -s "http://127.0.0.1:8082/debug/pprof/profile" > ./cpu-profile.out

go tool pprof -http=:8080 ./cpu-profile.out
```

## Documentation

The Hugo site uses the Doks layout, with content in `docs/content/docs/`.

```shell
task docs:serve
task docs:generate
task docs:check
task docs:build
```

`docs:generate` builds the API reference from Helm CRDs with crdoc. `docs:check`
checks generated-reference drift and local links and fragments under both root
and subpath deployments. `docs:build` writes to `dist/docs`; set `DOCS_BASE_URL`
for a different deployment URL. Keep npm dependencies locked and installed with
`npm ci --ignore-scripts`.

Run `task e2e` for a disposable cluster with automatic cleanup. The standalone
`e2e:build`, `e2e:exec`, and `e2e:destroy` tasks support a longer lived development
cluster. Set `KIND_CLUSTER` to select its name. The OpenBao tests need
`openbao.openbao.svc.cluster.local` to resolve to `127.0.0.1` on the host.

## Release images and provenance

Tag releases call the pinned `release-ko.yml` and `release-helm.yml` workflows in
[the central actions repository](https://github.com/projectcapsule/github-actions).
Build jobs have no publishing credentials or signing permission. A separate
publisher validates, publishes, signs, and attests their immutable artifacts.

PR image checks call the same central `build-ko.yml` workflow that releases use.
The controller supplies `base-image-dockerfile: Dockerfile.base`; the workflow
prepares its GnuPG-enabled base using Docker actions and a temporary registry
service, then provides `KO_DEFAULTBASEIMAGE` to the export Task. The checker uses
ko's default base. No repository-specific export script is needed.

For local controller builds, use `task image:build:controller`. To export the
checker without publishing:

```shell
task image:export COMPONENT=checker VERSION=1.2.3
```

Use a fresh `EXPORT_DIR`; its default is `dist/images/checker`. The output contains
an OCI layout in `image/` and native ko SPDX documents in `sbom/`. The controller
export uses the same Task with a GnuPG-enabled `KO_DEFAULTBASEIMAGE`. The Task
installs only pinned ko under `bin/release/`; it does not manage Docker or a registry.

See [release artifact verification](https://github.com/projectcapsule/sops-operator/blob/main/SECURITY.md)
for the required builder and source checks, image/chart signatures, native SBOMs,
and GoReleaser signature bundles. The isolated image/chart builders implement the
controls for SLSA Build Level 3; validate a GitHub-hosted release and its consumer
policy before claiming that level for released artifacts.
