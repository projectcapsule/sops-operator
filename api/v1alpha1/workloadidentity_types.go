// Copyright 2024-2025 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

// WorkloadIdentity binds a provider to one Kubernetes identity and one backend.
// +kubebuilder:validation:XValidation:rule="(has(self.aws) ? 1 : 0) + (has(self.azure) ? 1 : 0) + (has(self.gcp) ? 1 : 0) + (has(self.vault) ? 1 : 0) == 1",message="exactly one of aws, azure, gcp or vault is required"
type WorkloadIdentity struct {
	ServiceAccountRef ServiceAccountReference `json:"serviceAccountRef"`
	// Audience overrides the backend's default audience for Kubernetes tokens.
	// +optional
	// +kubebuilder:validation:MinLength=1
	Audience string `json:"audience,omitempty"`
	// +optional
	AWS *AWSWorkloadIdentity `json:"aws,omitempty"`
	// +optional
	Azure *AzureWorkloadIdentity `json:"azure,omitempty"`
	// +optional
	GCP *GCPWorkloadIdentity `json:"gcp,omitempty"`
	// +optional
	Vault *VaultWorkloadIdentity `json:"vault,omitempty"`
}

// ServiceAccountReference identifies the account whose tokens may be requested.
type ServiceAccountReference struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace"`
}

// AWSWorkloadIdentity uses STS AssumeRoleWithWebIdentity to access AWS KMS.
type AWSWorkloadIdentity struct {
	// +kubebuilder:validation:Pattern=`^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$`
	RoleARN string `json:"roleARN"`
	// Region selects the regional STS endpoint. KMS uses each key ARN's region.
	// +kubebuilder:validation:MinLength=1
	Region string `json:"region"`
}

// AzureWorkloadIdentity uses an Entra federated identity to access one Key Vault.
type AzureWorkloadIdentity struct {
	// +kubebuilder:validation:MinLength=1
	TenantID string `json:"tenantID"`
	// +kubebuilder:validation:MinLength=1
	ClientID string `json:"clientID"`
	// VaultURL pins the destination allowed in SOPS metadata.
	// +kubebuilder:validation:Pattern=`^https://[^/?#]+/?$`
	VaultURL string `json:"vaultURL"`
}

// GCPWorkloadIdentity uses Workload Identity Federation to access Cloud KMS.
type GCPWorkloadIdentity struct {
	// Provider is projects/NUMBER/locations/global/workloadIdentityPools/POOL/providers/PROVIDER.
	// +kubebuilder:validation:Pattern=`^projects/[0-9]+/locations/global/workloadIdentityPools/[^/]+/providers/[^/]+$`
	Provider string `json:"provider"`
	// ServiceAccount optionally impersonates this Google service account email.
	// Without it, grant KMS access directly to the federated principal.
	// +optional
	// +kubebuilder:validation:Pattern=`^[^/@]+@[^/]+\.iam\.gserviceaccount\.com$`
	ServiceAccount string `json:"serviceAccount,omitempty"`
}

// VaultWorkloadIdentity uses Kubernetes auth for Vault or OpenBao transit.
type VaultWorkloadIdentity struct {
	// Address pins the destination allowed in SOPS metadata. HTTPS is required.
	// +kubebuilder:validation:Pattern=`^https://[^/?#]+/?$`
	Address string `json:"address"`
	// +kubebuilder:validation:MinLength=1
	Role string `json:"role"`
	// Mount is the Kubernetes auth mount, without the auth/ prefix.
	// +optional
	// +kubebuilder:default=kubernetes
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$`
	Mount string `json:"mount,omitempty"`
	// Namespace is the Vault Enterprise namespace, if required.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// CABundle contains PEM certificates for a private Vault CA.
	// +optional
	CABundle string `json:"caBundle,omitempty"`
}
