// Copyright 2024-2025 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"github.com/peak-scale/sops-operator/internal/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SopsProviderSpec defines the desired state of SopsProvider.
// +kubebuilder:validation:XValidation:rule="!has(self.workloadIdentity) || !has(self.keys) || size(self.keys) == 0",message="keys and workloadIdentity are mutually exclusive"
type SopsProviderSpec struct {
	// Selector Referencing which Secrets can be encrypted by this provider
	// This selects effective SOPS Secrets
	SOPSSelectors []*api.NamespacedSelector `json:"sops"`
	// Select namespaces or secrets where decryption information for this
	// provider can be sourced from
	// +optional
	ProviderSecrets []*api.NamespacedSelector `json:"keys,omitempty"`
	// WorkloadIdentity authenticates with short-lived ServiceAccount tokens instead
	// of stored credentials. Only this provider's selected resources can use it.
	// +optional
	WorkloadIdentity *WorkloadIdentity `json:"workloadIdentity,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type==\"Ready\")].status",description="Reconcile Status"
// +kubebuilder:printcolumn:name="Status",type="string",JSONPath=".status.conditions[?(@.type==\"Ready\")].message",description="Reconcile Message"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp",description="Age"
// SopsProvider is the Schema for the sopsproviders API.
type SopsProvider struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	Spec SopsProviderSpec `json:"spec"`
	// +optional
	Status SopsProviderStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// SopsProviderList contains a list of SopsProvider.
type SopsProviderList struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []SopsProvider `json:"items"`
}
