<p align="center">
<a href="https://github.com/peak-scale/sops-operator/releases/latest">
  <img alt="GitHub release (latest SemVer)" src="https://img.shields.io/github/v/release/peak-scale/sops-operator?sort=semver">
</a>
<a href="https://artifacthub.io/packages/search?repo=sops-operator">
  <img src="https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/sops-operator" alt="Artifact Hub">
</a>
<a href="https://app.fossa.com/projects/git%2Bgithub.com%2Fpeak-scale%2Fsops-operator?ref=badge_small" alt="FOSSA Status"><img src="https://app.fossa.com/api/projects/git%2Bgithub.com%2Fpeak-scale%2Fsops-operator.svg?type=small"/></a>
<a href="https://codecov.io/gh/peak-scale/capsule-argo-addon">
  <img src="https://codecov.io/gh/peak-scale/capsule-argo-addon/graph/badge.svg?token=26QLMNSN54" alt="codecov">
</a>
</p>

> [!IMPORTANT]
> Regarding the code, most of the SOPS implementation was taken from the [Flux kustomize-constroller](https://github.com/fluxcd/kustomize-controller/blob/main/internal/decryptor/decryptor.go) project. We have left the License-Header as-is, if further attribution is wished, please open an issue. We go the idea from the existing [sops-operator](https://github.com/isindir/sops-secrets-operator). However the implementation was not optimal for our use-cases, that's why we decided to release our own solution.

# SOPS-Operator ❤️

![SOPS](https://avatars.githubusercontent.com/u/129185620?s=48&v=4)

We have always loved how [Flux handles Secrets with SOPS](https://fluxcd.io/flux/guides/mozilla-sops/), it's such a seamless experience. However we have noticed, that it's kind of hard to actually distribute keys to users in a kubernetes native way. That's why we built this operator. It introduces [Providers](docs/content/docs/guides/usage.md#sopsprovider-custom-resource), which select decryption keys or access to KMS stores and the [Secrets](docs/content/docs/guides/usage.md#sopssecret-custom-resource) allowed to use them. Providers support age, PGP, AWS KMS, Azure Key Vault, GCP Cloud KMS, and Vault/OpenBao transit. Cloud and Vault providers can use per-tenant ServiceAccounts through [workload identity](docs/content/docs/guides/workload-identity.md). Multiple providers can supply keys for one encrypted resource, including SOPS key groups. The operator works independently of your GitOps engine.


## Concept

This Operators introduces the concept of [SopsProviders](./docs/content/docs/guides/usage.md#sopsprovider-custom-resource). `SopsProviders` are created by Cluster-Administrators and are essentially a connecting-piece for collecting private-keys and [`SopsSecrets`](./docs/content/docs/guides/usage.md#sopssecret-custom-resource), which can use these keys for decryption.

With this option an Kubernetes users may manage their own keys and [`SopsSecrets`](./docs/content/docs/guides/usage.md#sopssecret-custom-resource). The implementation of `SopsSecrets` allows them to be applied to the Kubernetes API with sops encryption-meta. The entire decryption happens within the cluster. So a `SopsSecret` is applied the way it's stored eg. in git.

![Sops Operator](./docs/assets/sops-operator.drawio.png)

## Documentation

For AWS, Azure, GCP, or Vault/OpenBao access using per-provider Kubernetes
ServiceAccounts and short-lived tokens, see
[Tenant workload identities](docs/content/docs/guides/workload-identity.md).

Read the [documentation](https://peak-scale.github.io/sops-operator/) for installation,
usage, monitoring, and the API reference. The source is in [docs/content/docs](docs/content/docs/).

## Development

Use the locked toolchain and tasks shared by local development and CI:

```shell
devbox shell
task hooks:install
task --list
task test
task docs:serve
```

See the [development guide](docs/content/docs/development/contributing.md) for the
Kind environment, chart tasks, and documentation checks.

## Demo

Spin up a live demonstration of the addon on Killercoda:

- [https://killercoda.com/peakscale/course/solutions/multi-tenant-sops](https://killercoda.com/peakscale/course/solutions/multi-tenant-sops)

## Support

This addon is developed by the community. For enterprise support (production ready setup,tailor-made features) reach out to [Peak Scale](https://peakscale.ch/en/)

## License

Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.


[![FOSSA Status](https://app.fossa.com/api/projects/git%2Bgithub.com%2Fpeak-scale%2Fsops-operator.svg?type=large)](https://app.fossa.com/projects/git%2Bgithub.com%2Fpeak-scale%2Fsops-operator?ref=badge_large)
