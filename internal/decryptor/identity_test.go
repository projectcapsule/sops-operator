// Copyright 2024-2025 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package decryptor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/getsops/sops/v3/aes"
	"github.com/getsops/sops/v3/keyservice"
	"github.com/go-logr/logr"
	sopsv1alpha1 "github.com/peak-scale/sops-operator/api/v1alpha1"
	"github.com/peak-scale/sops-operator/internal/api"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func tokenClient(t *testing.T, account sopsv1alpha1.ServiceAccountReference, audience string, count *int) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithInterceptorFuncs(interceptor.Funcs{
		SubResourceCreate: func(_ context.Context, _ client.Client, resource string, obj, sub client.Object, _ ...client.SubResourceCreateOption) error {
			require.Equal(t, "token", resource)
			require.Equal(t, account.Name, obj.GetName())
			require.Equal(t, account.Namespace, obj.GetNamespace())
			req := sub.(*authenticationv1.TokenRequest)
			require.Equal(t, []string{audience}, req.Spec.Audiences)
			require.Equal(t, int64(600), *req.Spec.ExpirationSeconds)
			*count++
			req.Status.Token = "short-lived-jwt"
			return nil
		},
	}).Build()
}

func TestVaultWorkloadIdentityDecryptsSOPSWithoutStoredCredentials(t *testing.T) {
	dataKey := []byte("0123456789abcdef0123456789abcdef")
	logins := 0
	transit := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "tenant-vault", r.Header.Get("X-Vault-Namespace"))
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		switch r.URL.Path {
		case "/v1/auth/tenant-kubernetes/login":
			logins++
			require.Empty(t, r.Header.Get("X-Vault-Token"))
			require.Equal(t, map[string]string{"role": "tenant-a", "jwt": "short-lived-jwt"}, body)
			_, _ = w.Write([]byte(`{"auth":{"client_token":"ephemeral-vault-token"}}`))
		case "/v1/transit/decrypt/tenant-a":
			transit++
			require.Equal(t, "ephemeral-vault-token", r.Header.Get("X-Vault-Token"))
			require.Equal(t, "vault:v1:encrypted", body["ciphertext"])
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"plaintext": base64.StdEncoding.EncodeToString(dataKey)}})
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	account := sopsv1alpha1.ServiceAccountReference{Name: "decryptor", Namespace: "tenant-a"}
	w := &sopsv1alpha1.WorkloadIdentity{ServiceAccountRef: account, Audience: "tenant-a-vault", Vault: &sopsv1alpha1.VaultWorkloadIdentity{
		Address: server.URL, Role: "tenant-a", Mount: "tenant-kubernetes", Namespace: "tenant-vault",
		CABundle: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
	}}
	tokens := 0
	d := NewSOPSDecryptor("")
	d.UseWorkloadIdentitiesOnly()
	require.NoError(t, d.AddWorkloadIdentity(t.Context(), tokenClient(t, account, w.Audience, &tokens), &sopsv1alpha1.SopsProviderSpec{WorkloadIdentity: w}))
	require.Len(t, d.keyServiceServer(), 1)
	encrypted, err := aes.NewCipher().Encrypt("tenant-password", dataKey, "spec:secrets:stringData:password:")
	require.NoError(t, err)
	metadata := &api.Metadata{
		Vaultkeys:    []api.Vaultkey{{VaultAddress: server.URL, EnginePath: "transit", KeyName: "tenant-a", EncryptedDataKey: "vault:v1:encrypted", CreatedAt: time.Now().UTC().Format(time.RFC3339)}},
		LastModified: time.Now().UTC().Format(time.RFC3339), EncryptedRegex: "^(data|stringData)$", Version: "3.13.3",
	}
	for range 2 {
		item := &sopsv1alpha1.SopsSecretItem{Name: "result", StringData: map[string]string{"password": encrypted}}
		require.NoError(t, d.Decrypt(metadata, item, logr.Discard()))
		require.Equal(t, "tenant-password", item.StringData["password"])
	}
	// A new login/token request is used for each operation, never a static token.
	require.Equal(t, 2, tokens)
	require.Equal(t, 2, logins)
	require.Equal(t, 2, transit)
	// Credentials must not be forwarded to metadata-supplied addresses or paths.
	for _, key := range []*keyservice.VaultKey{
		{VaultAddress: "https://other.example", EnginePath: "transit", KeyName: "tenant-a"},
		{VaultAddress: server.URL, EnginePath: "../auth", KeyName: "tenant-a"},
		{VaultAddress: server.URL, EnginePath: "transit", KeyName: "%2e%2e"},
		{VaultAddress: server.URL, EnginePath: "transit", KeyName: "../other"},
	} {
		_, err := d.keyServiceServer()[0].Decrypt(t.Context(), &keyservice.DecryptRequest{Key: &keyservice.Key{KeyType: &keyservice.Key_VaultKey{VaultKey: key}}})
		require.Error(t, err)
	}
	require.Equal(t, 2, tokens)
}

func TestWorkloadIdentityDoesNotFallbackToLegacyOrOtherBackends(t *testing.T) {
	account := sopsv1alpha1.ServiceAccountReference{Name: "decryptor", Namespace: "tenant"}
	backends := map[string]*sopsv1alpha1.WorkloadIdentity{
		"aws":   {AWS: &sopsv1alpha1.AWSWorkloadIdentity{RoleARN: "arn:aws:iam::123456789012:role/tenant", Region: "us-east-1"}},
		"azure": {Azure: &sopsv1alpha1.AzureWorkloadIdentity{TenantID: "tenant", ClientID: "client", VaultURL: "https://tenant.vault.azure.net"}},
		"gcp":   {GCP: &sopsv1alpha1.GCPWorkloadIdentity{Provider: "projects/123/locations/global/workloadIdentityPools/pool/providers/kubernetes"}},
		"vault": {Vault: &sopsv1alpha1.VaultWorkloadIdentity{Address: "https://vault.example", Role: "tenant"}},
	}
	for name, identity := range backends {
		t.Run(name, func(t *testing.T) {
			identity.ServiceAccountRef = account
			tokens := 0
			d := NewSOPSDecryptor("")
			d.UseWorkloadIdentitiesOnly()
			d.SetVaultToken([]byte("must-never-be-used"))
			require.NoError(t, d.AddWorkloadIdentity(t.Context(), tokenClient(t, account, "unused", &tokens), &sopsv1alpha1.SopsProviderSpec{WorkloadIdentity: identity}))
			require.Len(t, d.keyServiceServer(), 1)
			_, err := d.keyServiceServer()[0].Decrypt(t.Context(), &keyservice.DecryptRequest{Key: &keyservice.Key{KeyType: &keyservice.Key_AgeKey{AgeKey: &keyservice.AgeKey{Recipient: "unused"}}}})
			require.Error(t, err)
			require.Zero(t, tokens)
		})
	}
	// Legacy decryptors still install their existing key service.
	require.Len(t, NewSOPSDecryptor("").keyServiceServer(), 1)
}

func TestIdentityTokenDoesNotExposeAPIResponseOnFailure(t *testing.T) {
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		SubResourceCreate: func(context.Context, client.Client, string, client.Object, client.Object, ...client.SubResourceCreateOption) error {
			return errors.New("sensitive-server-response")
		},
	}).Build()
	_, err := (identityToken{client: c}).token(t.Context())
	require.ErrorContains(t, err, "serviceaccounts/token RBAC")
	require.NotContains(t, err.Error(), "sensitive-server-response")
}

func TestVaultIdentityRejectsRedirectAndRedactsResponse(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			reached := false
			destination := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
			defer destination.Close()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", destination.URL)
				w.WriteHeader(status)
				_, _ = w.Write([]byte("sensitive-server-response"))
			}))
			defer server.Close()
			var result any
			err := vaultIdentityPost(t.Context(), &http.Client{Transport: server.Client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, server.URL, "", "jwt", map[string]string{}, &result)
			require.Error(t, err)
			require.False(t, reached)
			require.NotContains(t, err.Error(), "sensitive-server-response")
		})
	}
}

func TestValidateWorkloadIdentity(t *testing.T) {
	valid := &sopsv1alpha1.WorkloadIdentity{ServiceAccountRef: sopsv1alpha1.ServiceAccountReference{Name: "identity", Namespace: "tenant"}, Vault: &sopsv1alpha1.VaultWorkloadIdentity{Address: "https://vault.example", Role: "tenant"}}
	require.NoError(t, ValidateWorkloadIdentity(&sopsv1alpha1.SopsProviderSpec{}))
	require.NoError(t, ValidateWorkloadIdentity(&sopsv1alpha1.SopsProviderSpec{WorkloadIdentity: valid}))
	for name, mutate := range map[string]func(*sopsv1alpha1.WorkloadIdentity){
		"no backend":                func(w *sopsv1alpha1.WorkloadIdentity) { w.Vault = nil },
		"multiple backends":         func(w *sopsv1alpha1.WorkloadIdentity) { w.AWS = &sopsv1alpha1.AWSWorkloadIdentity{} },
		"missing account namespace": func(w *sopsv1alpha1.WorkloadIdentity) { w.ServiceAccountRef.Namespace = "" },
		"http":                      func(w *sopsv1alpha1.WorkloadIdentity) { w.Vault.Address = "http://vault.example" },
		"userinfo":                  func(w *sopsv1alpha1.WorkloadIdentity) { w.Vault.Address = "https://user:password@vault.example" },
		"address path":              func(w *sopsv1alpha1.WorkloadIdentity) { w.Vault.Address += "/v1" },
		"mount traversal":           func(w *sopsv1alpha1.WorkloadIdentity) { w.Vault.Mount = "../kubernetes" },
	} {
		t.Run(name, func(t *testing.T) {
			w := valid.DeepCopy()
			mutate(w)
			require.Error(t, ValidateWorkloadIdentity(&sopsv1alpha1.SopsProviderSpec{WorkloadIdentity: w}))
		})
	}
	require.Error(t, ValidateWorkloadIdentity(&sopsv1alpha1.SopsProviderSpec{WorkloadIdentity: valid, ProviderSecrets: []*api.NamespacedSelector{{}}}))
	for _, invalid := range []string{"", "/transit", "transit/", "a//b", "a/../b", "%2e%2e", "a?b", "a#b", "a\\b"} {
		require.False(t, validTransitPath(invalid), invalid)
	}
	require.True(t, validTransitPath("nested/transit"))
	require.False(t, validIdentityAddress("https://vault.example?"+strings.Repeat("a", 3)))
}
