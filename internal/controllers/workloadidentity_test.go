// Copyright 2024-2025 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/go-logr/logr"
	sopsv1alpha1 "github.com/peak-scale/sops-operator/api/v1alpha1"
	"github.com/peak-scale/sops-operator/internal/api"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"
)

func identityProvider() *sopsv1alpha1.SopsProvider {
	return &sopsv1alpha1.SopsProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "tenant-a"},
		Spec: sopsv1alpha1.SopsProviderSpec{
			SOPSSelectors: []*api.NamespacedSelector{{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"tenant": "a"}}}},
			WorkloadIdentity: &sopsv1alpha1.WorkloadIdentity{
				ServiceAccountRef: sopsv1alpha1.ServiceAccountReference{Name: "decryptor", Namespace: "tenant-a"},
				Vault:             &sopsv1alpha1.VaultWorkloadIdentity{Address: "https://vault.example", Role: "tenant-a"},
			},
		},
	}
}

func identityScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, sopsv1alpha1.AddToScheme(scheme))
	return scheme
}

func TestIdentityProviderDoesNotLoadKubernetesSecrets(t *testing.T) {
	provider := identityProvider()
	provider.Status.Providers = []*sopsv1alpha1.SopsProviderItemStatus{{
		Origin:    api.Origin{Name: "stale-static-key", Namespace: "tenant-b"},
		Condition: metav1.Condition{Status: metav1.ConditionTrue},
	}}
	c := fake.NewClientBuilder().WithScheme(identityScheme(t)).WithObjects(provider,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-a", Labels: map[string]string{"tenant": "a"}}},
	).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				t.Fatal("identity mode read a credential Secret")
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, obj client.ObjectList, opts ...client.ListOption) error {
			if _, ok := obj.(*corev1.SecretList); ok {
				t.Fatal("identity mode listed credential Secrets")
			}
			return c.List(ctx, obj, opts...)
		},
	}).Build()
	reconciler := &SopsProviderReconciler{Client: c}
	require.NoError(t, reconciler.reconcile(t.Context(), logr.Discard(), provider))
	require.Empty(t, provider.Status.Providers)
	secret := &sopsv1alpha1.SopsSecret{ObjectMeta: metav1.ObjectMeta{Name: "encrypted", Namespace: "tenant-a"}, Sops: &api.Metadata{}}
	_, d, cleanup, err := fetchDecryptionProviders(t.Context(), c, logr.Discard(), SopsSecretReconcilerConfig{EnableStatus: true}, &secret.Status, secret)
	if cleanup != nil {
		defer cleanup()
	}
	require.NoError(t, err)
	require.NotNil(t, d)
	require.Len(t, secret.Status.Providers, 1)
	require.Equal(t, "tenant-a", secret.Status.Providers[0].Name)
	secret.Namespace = "tenant-b"
	_, _, cleanup, err = fetchDecryptionProviders(t.Context(), c, logr.Discard(), SopsSecretReconcilerConfig{}, &secret.Status, secret)
	if cleanup != nil {
		defer cleanup()
	}
	require.ErrorContains(t, err, "no decryption providers")
}

func TestMixedIdentityAndLegacyProvidersAreRejected(t *testing.T) {
	provider := identityProvider()
	provider.Spec.SOPSSelectors = []*api.NamespacedSelector{nil}
	legacy := &sopsv1alpha1.SopsProvider{ObjectMeta: metav1.ObjectMeta{Name: "legacy"}, Spec: sopsv1alpha1.SopsProviderSpec{SOPSSelectors: []*api.NamespacedSelector{nil}}}
	c := fake.NewClientBuilder().WithScheme(identityScheme(t)).WithObjects(provider, legacy).Build()
	secret := &sopsv1alpha1.SopsSecret{Sops: &api.Metadata{}}
	_, _, cleanup, err := fetchDecryptionProviders(t.Context(), c, logr.Discard(), SopsSecretReconcilerConfig{}, &secret.Status, secret)
	if cleanup != nil {
		defer cleanup()
	}
	require.ErrorContains(t, err, "use disjoint provider selectors")
}

func TestLegacyAgeProviderStillDecrypts(t *testing.T) {
	var secret sopsv1alpha1.SopsSecret
	var key corev1.Secret
	data, err := os.ReadFile("../../e2e/testdata/age/secret-key-1.enc.yaml")
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(data, &secret))
	data, err = os.ReadFile("../../e2e/testdata/age/keys/key-1.yaml")
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(data, &key))
	key.Namespace = "tenant"
	provider := &sopsv1alpha1.SopsProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy"},
		Spec:       sopsv1alpha1.SopsProviderSpec{SOPSSelectors: []*api.NamespacedSelector{nil}},
		Status:     sopsv1alpha1.SopsProviderStatus{Providers: []*sopsv1alpha1.SopsProviderItemStatus{{Origin: api.Origin{Name: key.Name, Namespace: key.Namespace}, Condition: metav1.Condition{Status: metav1.ConditionTrue}}}},
	}
	c := fake.NewClientBuilder().WithScheme(identityScheme(t)).WithObjects(provider, &key).Build()
	_, d, cleanup, err := fetchDecryptionProviders(t.Context(), c, logr.Discard(), SopsSecretReconcilerConfig{}, &secret.Status, &secret)
	if cleanup != nil {
		defer cleanup()
	}
	require.NoError(t, err)
	require.NoError(t, d.Decrypt(secret.Sops, secret.Spec.Secrets[0], logr.Discard()))
	require.Equal(t, "data-value0", secret.Spec.Secrets[0].StringData["data-name0"])
	require.Equal(t, "ZGF0YS12YWx1ZTE=", secret.Spec.Secrets[0].Data["data-name1"])
}

func TestCredentialSetupErrorsAreReported(t *testing.T) {
	provider := identityProvider()
	provider.Spec.SOPSSelectors = []*api.NamespacedSelector{nil}
	provider.Spec.WorkloadIdentity.Vault.Address = "http://invalid.example"
	c := fake.NewClientBuilder().WithScheme(identityScheme(t)).WithObjects(provider).Build()
	for name, reconcile := range map[string]func() error{
		"namespaced": func() error {
			return (&SopsSecretReconciler{Client: c}).reconcile(t.Context(), logr.Discard(), &sopsv1alpha1.SopsSecret{Sops: &api.Metadata{}})
		},
		"global": func() error {
			return (&GlobalSopsSecretReconciler{Client: c}).reconcile(t.Context(), logr.Discard(), &sopsv1alpha1.GlobalSopsSecret{Sops: &api.Metadata{}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := reconcile()
			require.ErrorContains(t, err, "HTTPS address")
			require.False(t, errors.Is(err, context.Canceled))
		})
	}
}
