// Copyright 2024-2025 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package decryptor

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/getsops/sops/v3/keyservice"
	sopsv1alpha1 "github.com/peak-scale/sops-operator/api/v1alpha1"
	"github.com/stretchr/testify/require"
)

type identityRoundTripper func(*http.Request) (*http.Response, error)

func (f identityRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func identityResponse(r *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func TestAWSWorkloadIdentityExchangesTokenAndDecrypts(t *testing.T) {
	// These must have no effect on the new explicit credential path.
	t.Setenv("AWS_ACCESS_KEY_ID", "ambient-key-must-not-be-used")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-secret-must-not-be-used")
	t.Setenv("AWS_ENDPOINT_URL", "https://wrong.example")
	account := sopsv1alpha1.ServiceAccountReference{Name: "decryptor", Namespace: "tenant-a"}
	tokens, exchanges, decrypts := 0, 0, 0
	d := NewSOPSDecryptor("")
	d.UseWorkloadIdentitiesOnly()
	d.identityHTTPClient = &http.Client{Transport: identityRoundTripper(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "sts.us-east-1.amazonaws.com":
			exchanges++
			require.NoError(t, r.ParseForm())
			require.Equal(t, "AssumeRoleWithWebIdentity", r.Form.Get("Action"))
			require.Equal(t, "short-lived-jwt", r.Form.Get("WebIdentityToken"))
			require.Equal(t, "arn:aws:iam::123456789012:role/tenant-a", r.Form.Get("RoleArn"))
			return identityResponse(r, `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>tenant-key</AccessKeyId><SecretAccessKey>tenant-secret</SecretAccessKey><SessionToken>tenant-session</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`), nil
		case "kms.eu-west-1.amazonaws.com":
			decrypts++
			require.Contains(t, r.Header.Get("Authorization"), "Credential=tenant-key/")
			require.Equal(t, "tenant-session", r.Header.Get("X-Amz-Security-Token"))
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "arn:aws:kms:eu-west-1:123456789012:key/key-a", body["KeyId"])
			require.Equal(t, map[string]any{"tenant": "a"}, body["EncryptionContext"])
			return identityResponse(r, `{"Plaintext":"cGxhaW50ZXh0"}`), nil
		default:
			t.Fatalf("unexpected endpoint: %s", r.URL)
			return nil, nil
		}
	})}
	w := &sopsv1alpha1.WorkloadIdentity{ServiceAccountRef: account, AWS: &sopsv1alpha1.AWSWorkloadIdentity{RoleARN: "arn:aws:iam::123456789012:role/tenant-a", Region: "us-east-1"}}
	require.NoError(t, d.AddWorkloadIdentity(t.Context(), tokenClient(t, account, "sts.amazonaws.com", &tokens), &sopsv1alpha1.SopsProviderSpec{WorkloadIdentity: w}))
	key := &keyservice.KmsKey{Arn: "arn:aws:kms:eu-west-1:123456789012:key/key-a", Context: map[string]string{"tenant": "a"}}
	req := &keyservice.DecryptRequest{Key: &keyservice.Key{KeyType: &keyservice.Key_KmsKey{KmsKey: key}}, Ciphertext: []byte(base64.StdEncoding.EncodeToString([]byte("ciphertext")))}
	resp, err := d.keyServiceServer()[0].Decrypt(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, "plaintext", string(resp.Plaintext))
	require.Equal(t, 1, tokens)
	require.Equal(t, 1, exchanges)
	require.Equal(t, 1, decrypts)
	key.Role = "arn:aws:iam::123456789012:role/other"
	_, err = d.keyServiceServer()[0].Decrypt(t.Context(), req)
	require.ErrorContains(t, err, "cannot override")
	require.Equal(t, 1, tokens)
}

func TestGCPWorkloadIdentityExchangesTokenAndDecrypts(t *testing.T) {
	for _, impersonate := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "impersonation"}[impersonate], func(t *testing.T) {
			account := sopsv1alpha1.ServiceAccountReference{Name: "decryptor", Namespace: "tenant-a"}
			tokens, exchanges, decrypts, impersonations := 0, 0, 0, 0
			provider := "projects/123/locations/global/workloadIdentityPools/pool/providers/kubernetes"
			d := NewSOPSDecryptor("")
			d.UseWorkloadIdentitiesOnly()
			d.identityHTTPClient = &http.Client{Transport: identityRoundTripper(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "sts.googleapis.com":
					exchanges++
					require.NoError(t, r.ParseForm())
					require.Equal(t, "short-lived-jwt", r.Form.Get("subject_token"))
					require.Equal(t, "//iam.googleapis.com/"+provider, r.Form.Get("audience"))
					return identityResponse(r, `{"access_token":"federated-token","token_type":"Bearer","expires_in":3600}`), nil
				case "iamcredentials.googleapis.com":
					impersonations++
					require.Contains(t, r.URL.Path, "tenant@project.iam.gserviceaccount.com:generateAccessToken")
					require.Equal(t, "Bearer federated-token", r.Header.Get("Authorization"))
					return identityResponse(r, `{"accessToken":"impersonated-token","expireTime":"2099-01-01T00:00:00Z"}`), nil
				case "cloudkms.googleapis.com":
					decrypts++
					wantToken := "federated-token"
					if impersonate {
						wantToken = "impersonated-token"
					}
					require.Equal(t, "Bearer "+wantToken, r.Header.Get("Authorization"))
					require.Equal(t, "/v1/projects/123/locations/global/keyRings/tenant/cryptoKeys/a:decrypt", r.URL.Path)
					return identityResponse(r, `{"plaintext":"cGxhaW50ZXh0"}`), nil
				default:
					t.Fatalf("unexpected endpoint: %s", r.URL)
					return nil, nil
				}
			})}
			w := &sopsv1alpha1.WorkloadIdentity{ServiceAccountRef: account, GCP: &sopsv1alpha1.GCPWorkloadIdentity{Provider: provider}}
			if impersonate {
				w.GCP.ServiceAccount = "tenant@project.iam.gserviceaccount.com"
			}
			require.NoError(t, d.AddWorkloadIdentity(t.Context(), tokenClient(t, account, "https://iam.googleapis.com/"+provider, &tokens), &sopsv1alpha1.SopsProviderSpec{WorkloadIdentity: w}))
			resp, err := d.keyServiceServer()[0].Decrypt(t.Context(), &keyservice.DecryptRequest{
				Key:        &keyservice.Key{KeyType: &keyservice.Key_GcpKmsKey{GcpKmsKey: &keyservice.GcpKmsKey{ResourceId: "projects/123/locations/global/keyRings/tenant/cryptoKeys/a"}}},
				Ciphertext: []byte(base64.StdEncoding.EncodeToString([]byte("ciphertext"))),
			})
			require.NoError(t, err)
			require.Equal(t, "plaintext", string(resp.Plaintext))
			require.Equal(t, 1, tokens)
			require.Equal(t, 1, exchanges)
			require.Equal(t, 1, decrypts)
			require.Equal(t, map[bool]int{false: 0, true: 1}[impersonate], impersonations)
		})
	}
}

func TestAzureWorkloadIdentityExchangesTokenAndDecrypts(t *testing.T) {
	t.Setenv("AZURE_AUTHORITY_HOST", "https://wrong.example")
	account := sopsv1alpha1.ServiceAccountReference{Name: "decryptor", Namespace: "tenant-a"}
	tokens, exchanges, decrypts := 0, 0, 0
	tenant := "00000000-0000-0000-0000-000000000001"
	d := NewSOPSDecryptor("")
	d.UseWorkloadIdentitiesOnly()
	d.identityHTTPClient = &http.Client{Transport: identityRoundTripper(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "login.microsoftonline.com" && strings.Contains(r.URL.Path, "/discovery/instance"):
			return identityResponse(r, `{"tenant_discovery_endpoint":"https://login.microsoftonline.com/`+tenant+`/v2.0/.well-known/openid-configuration","metadata":[{"preferred_network":"login.microsoftonline.com","preferred_cache":"login.microsoftonline.com","aliases":["login.microsoftonline.com"]}]}`), nil
		case r.URL.Host == "login.microsoftonline.com" && strings.Contains(r.URL.Path, "/.well-known/"):
			return identityResponse(r, `{"authorization_endpoint":"https://login.microsoftonline.com/`+tenant+`/oauth2/v2.0/authorize","token_endpoint":"https://login.microsoftonline.com/`+tenant+`/oauth2/v2.0/token","issuer":"https://login.microsoftonline.com/`+tenant+`/v2.0"}`), nil
		case r.URL.Host == "login.microsoftonline.com" && strings.HasSuffix(r.URL.Path, "/token"):
			exchanges++
			require.NoError(t, r.ParseForm())
			require.Equal(t, "short-lived-jwt", r.Form.Get("client_assertion"))
			require.Equal(t, "tenant-client", r.Form.Get("client_id"))
			return identityResponse(r, `{"access_token":"azure-token","token_type":"Bearer","expires_in":3600}`), nil
		case r.URL.Host == "tenant.vault.azure.net":
			if r.Header.Get("Authorization") == "" {
				resp := identityResponse(r, "")
				resp.StatusCode = http.StatusUnauthorized
				resp.Header.Set("WWW-Authenticate", `Bearer authorization="https://login.microsoftonline.com/`+tenant+`", resource="https://vault.azure.net"`)
				return resp, nil
			}
			decrypts++
			require.Equal(t, "Bearer azure-token", r.Header.Get("Authorization"))
			require.Equal(t, "/keys/a/version/decrypt", r.URL.Path)
			return identityResponse(r, `{"value":"cGxhaW50ZXh0"}`), nil
		default:
			t.Fatalf("unexpected endpoint: %s", r.URL)
			return nil, nil
		}
	})}
	w := &sopsv1alpha1.WorkloadIdentity{ServiceAccountRef: account, Azure: &sopsv1alpha1.AzureWorkloadIdentity{TenantID: tenant, ClientID: "tenant-client", VaultURL: "https://tenant.vault.azure.net"}}
	require.NoError(t, d.AddWorkloadIdentity(t.Context(), tokenClient(t, account, "api://AzureADTokenExchange", &tokens), &sopsv1alpha1.SopsProviderSpec{WorkloadIdentity: w}))
	key := &keyservice.AzureKeyVaultKey{VaultUrl: w.Azure.VaultURL, Name: "a", Version: "version"}
	req := &keyservice.DecryptRequest{Key: &keyservice.Key{KeyType: &keyservice.Key_AzureKeyvaultKey{AzureKeyvaultKey: key}}, Ciphertext: []byte(base64.RawURLEncoding.EncodeToString([]byte("ciphertext")))}
	resp, err := d.keyServiceServer()[0].Decrypt(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, "plaintext", string(resp.Plaintext))
	require.Equal(t, 1, tokens)
	require.Equal(t, 1, exchanges)
	require.Equal(t, 1, decrypts)
	key.VaultUrl = "https://other.vault.azure.net"
	_, err = d.keyServiceServer()[0].Decrypt(t.Context(), req)
	require.ErrorContains(t, err, "does not belong")
	require.Equal(t, 1, tokens)
}
