---
title: Tenant workload identities
weight: 15
---

Use `SopsProvider.spec.workloadIdentity` to authenticate separately for each
tenant without storing cloud credentials or Vault tokens in Kubernetes Secrets
or mounting them into the controller. The operator requests a short-lived token
for the provider's Kubernetes ServiceAccount and exchanges it with the selected
backend. It supports AWS KMS, Azure Key Vault, GCP Cloud KMS, and Vault/OpenBao
transit.

Existing providers using `spec.keys` keep their existing behavior. No migration
is required. Workload identity is optional and requires additional, explicit
token-request permissions.

## Identity and access boundaries

Cluster administrators manage `SopsProvider` resources. Each provider specifies
one ServiceAccount (including its namespace), one backend, and selectors for
the encrypted resources allowed to use it. Tenants do not choose an arbitrary
ServiceAccount through their `SopsSecret` manifests. Use a distinct ServiceAccount
and narrowly scoped remote role/policy for each tenant.

Identity providers never use the controller's ambient cloud credentials, Vault
token, or local keyring as a fallback. A failed exchange fails decryption.
Credentials stay in memory for the current reconciliation; the operator does
not write them to files, environment variables, Kubernetes Secrets, or status.
Kubernetes tokens request a 600-second lifetime, subject to API server policy.
Cloud access credentials have the lifetime assigned by the backend. Vault logs
in for each decryption; configure a short `token_ttl` and `token_max_ttl` on its
role because the issued tokens are left to expire.

The shared controller remains trusted: it can request tokens for the accounts
you authorize, decrypt data, and write the resulting Kubernetes Secrets. This
feature removes stored tenant credentials and separates backend permissions;
it does not remove plaintext handling from the controller. Separate controller
instances are required if tenants must not share that trust boundary.

Protect provider writes and namespace labels from tenant modification. A
namespace selector matching zero namespaces grants access to none. As with
existing providers, `GlobalSopsSecret` is cluster-scoped and its provider
selection ignores namespace selectors; restrict creation of these resources to
trusted administrators and use resource label selectors when needed.

## ServiceAccount and token-request RBAC

Create the tenant namespace first, then an identity account. It does not need
Kubernetes Secret permissions or a mounted service account token:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: sops-decryptor
  namespace: tenant-a
automountServiceAccountToken: false
```

Allow the controller to request tokens only for this account. With Helm, add:

```yaml
rbac:
  serviceAccountTokenAccess:
    - name: sops-decryptor
      namespace: tenant-a
```

The chart creates a Role and RoleBinding in each listed namespace, granting
`create` on `serviceaccounts/token` for the exact account name. An omitted list
or `serviceAccountTokenAccess: []` creates no token-request grants; it does not
allow every ServiceAccount. Each provider must still specify a
`workloadIdentity.serviceAccountRef`.

This list generates Kubernetes RBAC, rather than an additional allowlist inside
the operator. You can leave it empty and manage token-request permissions
yourself. The controller can use any referenced ServiceAccount for which its
effective Kubernetes RBAC permits token creation. With the chart-generated
permissions, add each account to the list. With namespace-wide or cluster-wide
self-managed permissions, accounts do not need individual Helm entries.

When `rbac.enabled: false`, manage all controller RBAC yourself, including the
controller's normal permissions. To manage only token-request RBAC yourself,
leave `rbac.enabled: true` and `serviceAccountTokenAccess: []`.

### Self-managed access to named accounts

The equivalent manual configuration for one account is below. Replace the
controller account and namespace in `subjects` with those of your installation.
Add more names to `resourceNames` to authorize several accounts in this namespace:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: sops-token-request
  namespace: tenant-a
rules:
  - apiGroups: [""]
    resources: [serviceaccounts/token]
    resourceNames: [sops-decryptor]
    verbs: [create]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: sops-token-request
  namespace: tenant-a
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: sops-token-request
subjects:
  - kind: ServiceAccount
    name: sops-operator
    namespace: sops-operator
```

### Self-managed access to any account in a namespace

To support any number of ServiceAccounts in `tenant-a`, omit `resourceNames`.
This grants token-request access to all current and future ServiceAccounts in
that namespace, without changing Helm values when an account is added. The
accounts must already exist; this permission does not create ServiceAccounts.
Apply the Role and RoleBinding in each namespace you want to authorize:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: sops-token-request-namespace
  namespace: tenant-a
rules:
  - apiGroups: [""]
    resources: [serviceaccounts/token]
    verbs: [create]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: sops-token-request-namespace
  namespace: tenant-a
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: sops-token-request-namespace
subjects:
  - kind: ServiceAccount
    name: sops-operator
    namespace: sops-operator
```

### Self-managed access to any account across the cluster

If your installation should support arbitrary accounts and namespaces, use a
ClusterRole and ClusterRoleBinding instead. This authorizes token requests for
all current and future ServiceAccounts in all namespaces. Providers still name
the account they use, and cloud/Vault trust policies still determine its remote
permissions. Keep provider writes restricted to cluster administrators.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: sops-token-request-cluster
rules:
  - apiGroups: [""]
    resources: [serviceaccounts/token]
    verbs: [create]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: sops-token-request-cluster
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: sops-token-request-cluster
subjects:
  - kind: ServiceAccount
    name: sops-operator
    namespace: sops-operator
```

Choose the grant matching your intended scope; the broader examples do not
require the named-account grants as well. For the distinction between Role and
ClusterRole bindings, see the
[Kubernetes RBAC documentation](https://kubernetes.io/docs/reference/access-authn-authz/rbac/).

## AWS KMS

Register the Kubernetes OIDC issuer in IAM and configure a role trust policy for
`sts:AssumeRoleWithWebIdentity`. Bind the subject to
`system:serviceaccount:tenant-a:sops-decryptor` and the audience to
`sts.amazonaws.com`. Grant the role `kms:Decrypt` on the tenant's keys, and allow
the role in the KMS key policy. This uses OIDC federation, including IRSA-style
trust, rather than EKS Pod Identity.

```yaml
apiVersion: addons.projectcapsule.dev/v1alpha1
kind: SopsProvider
metadata:
  name: tenant-a-aws
spec:
  sops:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: tenant-a
  workloadIdentity:
    serviceAccountRef:
      name: sops-decryptor
      namespace: tenant-a
    aws:
      roleARN: arn:aws:iam::123456789012:role/tenant-a-sops
      region: eu-central-1
```

`region` selects the regional STS endpoint. Each KMS request uses the region in
its key ARN. Encrypt documents normally with SOPS `kms` recipients. SOPS metadata
may omit `role` or repeat the configured role; it cannot select another role.
Encryption contexts are passed through unchanged.

See [AWS web identity federation](https://docs.aws.amazon.com/STS/latest/APIReference/API_AssumeRoleWithWebIdentity.html)
for the exchange and trust requirements.

## Azure Key Vault

Create a federated identity credential on an Entra application or managed
identity. Trust the Kubernetes issuer, subject
`system:serviceaccount:tenant-a:sops-decryptor`, and audience
`api://AzureADTokenExchange`. Grant its principal permission to decrypt with the
tenant's Key Vault keys. The implementation uses Azure Public Cloud.

Create a provider for the tenant's Key Vault:

```yaml
apiVersion: addons.projectcapsule.dev/v1alpha1
kind: SopsProvider
metadata:
  name: tenant-a-azure
spec:
  sops:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: tenant-a
  workloadIdentity:
    serviceAccountRef:
      name: sops-decryptor
      namespace: tenant-a
    azure:
      tenantID: 00000000-0000-0000-0000-000000000001
      clientID: 00000000-0000-0000-0000-000000000002
      vaultURL: https://tenant-a.vault.azure.net
```

Encrypt using SOPS `azure_kv` recipients. Their `vault_url` must match the
configured `vaultURL` (a trailing slash is allowed). Other destinations are
rejected before authentication.

See [Microsoft workload identity federation](https://learn.microsoft.com/en-us/entra/workload-id/workload-identity-federation)
for trust configuration.

## GCP Cloud KMS

Configure a Workload Identity Pool OIDC provider to trust the Kubernetes issuer
and map `google.subject` to `assertion.sub`. Restrict access to
`system:serviceaccount:tenant-a:sops-decryptor` using IAM bindings and provider
attribute conditions. Grant `roles/cloudkms.cryptoKeyDecrypter` only on the
tenant's keys.

Create a provider for the tenant's federated GCP identity:

```yaml
apiVersion: addons.projectcapsule.dev/v1alpha1
kind: SopsProvider
metadata:
  name: tenant-a-gcp
spec:
  sops:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: tenant-a
  workloadIdentity:
    serviceAccountRef:
      name: sops-decryptor
      namespace: tenant-a
    gcp:
      provider: projects/123456789012/locations/global/workloadIdentityPools/kubernetes/providers/cluster
      # Optional: omit for direct access by the federated principal.
      serviceAccount: tenant-a-sops@my-project.iam.gserviceaccount.com
```

For service account impersonation, grant the federated principal
`roles/iam.workloadIdentityUser` on that Google service account and grant the
service account the KMS role. The default Kubernetes token audience is
`https://iam.googleapis.com/` followed by `gcp.provider`. The STS exchange uses
the corresponding `//iam.googleapis.com/` resource audience.

If the OIDC provider expects a custom token audience, set
`workloadIdentity.audience` to that value. Use SOPS `gcp_kms` recipients normally.
This is explicit token federation and does not depend on the controller Pod's
GKE metadata identity.

See [Google's Kubernetes federation setup](https://docs.cloud.google.com/iam/docs/workload-identity-federation-with-kubernetes)
for issuer discovery, direct access and impersonation configuration.

## Vault and OpenBao transit

Enable the Kubernetes auth method on each Vault/OpenBao instance and configure
it to validate tokens from your cluster. Vault needs Kubernetes TokenReview
access, commonly through a reviewer account with `system:auth-delegator`.
That permission belongs to Vault's reviewer, not the operator or tenant account.

Create a transit policy limited to the tenant key, for example:

```hcl
path "transit/decrypt/tenant-a" {
  capabilities = ["update"]
}
```

Bind the policy to an auth role with the exact service account name, namespace
and audience. Using the Vault CLI (use `bao` for OpenBao):

```shell
vault write auth/kubernetes/role/tenant-a \
  bound_service_account_names=sops-decryptor \
  bound_service_account_namespaces=tenant-a \
  audience=vault \
  token_policies=tenant-a-sops \
  token_ttl=10m token_max_ttl=10m
```

Create a provider for this Vault/OpenBao instance and auth role:

```yaml
apiVersion: addons.projectcapsule.dev/v1alpha1
kind: SopsProvider
metadata:
  name: tenant-a-vault
spec:
  sops:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: tenant-a
  workloadIdentity:
    serviceAccountRef:
      name: sops-decryptor
      namespace: tenant-a
    vault:
      address: https://vault.example.com:8200
      role: tenant-a
      mount: kubernetes
      # Optional Vault Enterprise namespace:
      # namespace: tenants/tenant-a
      # Optional PEM CA certificates for a private CA:
      # caBundle: |
      #   -----BEGIN CERTIFICATE-----
      #   ...
      #   -----END CERTIFICATE-----
```

The default token audience is `vault`; change `workloadIdentity.audience` to
match your auth role if needed. `mount` defaults to `kubernetes` and excludes the
`auth/` prefix. HTTPS and certificate verification are required. Vault TLS,
address, namespace, and token environment variables do not configure this path.
HTTP redirects are rejected.

Encrypt with the corresponding SOPS `hc_vault_transit_uri`, for example
`https://vault.example.com:8200/v1/transit/keys/tenant-a`. The SOPS metadata's
`vault_address` must match the configured address; it cannot redirect credentials
to another instance. Create separate providers for different instances or roles.

See the [Vault Kubernetes auth API](https://developer.hashicorp.com/vault/api-docs/auth/kubernetes)
for auth backend configuration and role bindings.

## Compatibility and troubleshooting

- `keys` and `workloadIdentity` cannot be configured on the same provider.
- Several identity providers may select one resource, including for SOPS key
  groups. Their credentials are tried independently. An identity provider and a
  legacy provider cannot both select the same resource: adjust their selectors
  during migration. This prevents the legacy ambient credential fallback from
  bypassing the selected identity.
- Provider readiness validates configuration. Authentication and remote key
  access are checked when a selected secret is decrypted. Identity providers
  have no credential Secret entries in `status.providers`, so `status.size` is 0.
- Secret failures are reported as not ready and retried at the configured failed
  secrets interval. Editing a provider also reconciles its selected resources.
- If token requests fail, verify the ServiceAccount exists and check
  `kubectl auth can-i create serviceaccounts/sops-decryptor --subresource=token
  --namespace=tenant-a --as=system:serviceaccount:sops-operator:sops-operator`.
- If federation fails, check issuer reachability, exact subject and audience,
  remote trust configuration, and decrypt permissions. Error messages omit
  remote response bodies to keep credentials out of status and logs.
