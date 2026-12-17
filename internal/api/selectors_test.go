// Copyright 2024-2025 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestNamespaceSelectorsFailClosed(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-a", Labels: map[string]string{"tenant": "a"}}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-b", Labels: map[string]string{"tenant": "b"}}},
	).Build()
	objects := []metav1.Object{
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "key", Namespace: "tenant-a"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "key", Namespace: "tenant-b"}},
	}
	for tenant, expected := range map[string]int{"a": 1, "missing": 0} {
		t.Run(tenant, func(t *testing.T) {
			selector := &NamespacedSelector{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"tenant": tenant}}}
			matched, err := selector.MatchObjects(t.Context(), c, objects)
			require.NoError(t, err)
			require.Len(t, matched, expected)
			for _, obj := range objects {
				match, err := selector.SingleMatch(t.Context(), c, obj)
				require.NoError(t, err)
				require.Equal(t, tenant == "a" && obj.GetNamespace() == "tenant-a", match)
			}
		})
	}
	match, err := (&NamespacedSelector{}).SingleMatch(t.Context(), c, objects[1])
	require.NoError(t, err)
	require.True(t, match)
}
