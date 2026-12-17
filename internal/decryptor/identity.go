// Copyright 2024-2025 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package decryptor

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	cloudkms "cloud.google.com/go/kms/apiv1"
	"cloud.google.com/go/kms/apiv1/kmspb"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/getsops/sops/v3/keyservice"
	sopsv1alpha1 "github.com/peak-scale/sops-operator/api/v1alpha1"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google/externalaccount"
	"google.golang.org/api/option"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ValidateWorkloadIdentity also validates configurations loaded without CRD admission.
func ValidateWorkloadIdentity(spec *sopsv1alpha1.SopsProviderSpec) error {
	w := spec.WorkloadIdentity
	if w == nil {
		return nil
	}
	if len(spec.ProviderSecrets) != 0 {
		return errors.New("keys and workloadIdentity are mutually exclusive")
	}
	if w.ServiceAccountRef.Name == "" || w.ServiceAccountRef.Namespace == "" ||
		len(validation.IsDNS1123Subdomain(w.ServiceAccountRef.Name)) != 0 ||
		len(validation.IsDNS1123Label(w.ServiceAccountRef.Namespace)) != 0 {
		return errors.New("workloadIdentity requires a valid serviceAccountRef name and namespace")
	}
	count := 0
	for _, present := range []bool{w.AWS != nil, w.Azure != nil, w.GCP != nil, w.Vault != nil} {
		if present {
			count++
		}
	}
	if count != 1 {
		return errors.New("workloadIdentity requires exactly one backend")
	}
	switch {
	case w.AWS != nil:
		role, err := arn.Parse(w.AWS.RoleARN)
		if err != nil || role.Service != "iam" || !strings.HasPrefix(role.Resource, "role/") || w.AWS.Region == "" {
			return errors.New("AWS workload identity requires a role ARN and region")
		}
	case w.Azure != nil:
		if w.Azure.TenantID == "" || w.Azure.ClientID == "" || !validIdentityAddress(w.Azure.VaultURL) {
			return errors.New("Azure workload identity requires tenantID, clientID and an HTTPS vaultURL")
		}
	case w.GCP != nil:
		if ok, _ := regexp.MatchString(`^projects/[0-9]+/locations/global/workloadIdentityPools/[^/]+/providers/[^/]+$`, w.GCP.Provider); !ok {
			return errors.New("GCP workload identity requires a workload identity provider resource name")
		}
		if w.GCP.ServiceAccount != "" {
			if ok, _ := regexp.MatchString(`^[^/@]+@[^/]+\.iam\.gserviceaccount\.com$`, w.GCP.ServiceAccount); !ok {
				return errors.New("GCP serviceAccount must be a Google service account email")
			}
		}
	case w.Vault != nil:
		if !validIdentityAddress(w.Vault.Address) || w.Vault.Role == "" || (w.Vault.Mount != "" && !validAuthMount(w.Vault.Mount)) {
			return errors.New("Vault workload identity requires an HTTPS address, role and valid auth mount")
		}
	}
	return nil
}

func validIdentityAddress(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

func validAuthMount(mount string) bool {
	ok, _ := regexp.MatchString(`^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$`, mount)
	return ok
}

// identityToken requests only short-lived, audience-bound tokens. Tokens are
// never saved in Kubernetes Secrets, files, environment variables or status.
type identityToken struct {
	client   client.Client
	account  sopsv1alpha1.ServiceAccountReference
	audience string
}

func (t identityToken) token(ctx context.Context) (string, error) {
	expiration := int64(600)
	req := &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{
		Audiences: []string{t.audience}, ExpirationSeconds: &expiration,
	}}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: t.account.Name, Namespace: t.account.Namespace}}
	if err := t.client.SubResource("token").Create(ctx, sa, req); err != nil {
		// Do not include API response bodies, which could contain credentials.
		return "", errors.New("cannot request workload identity ServiceAccount token; check the account and serviceaccounts/token RBAC")
	}
	if req.Status.Token == "" {
		return "", errors.New("ServiceAccount TokenRequest returned an empty token")
	}
	return req.Status.Token, nil
}

// The AWS SDK's retriever does not accept a context, so retain the context of
// this reconciliation rather than using an unbounded background request.
type awsIdentityToken struct {
	identityToken
	ctx context.Context
}

func (t awsIdentityToken) GetIdentityToken() ([]byte, error) {
	token, err := t.token(t.ctx)
	return []byte(token), err
}

func (t identityToken) SubjectToken(ctx context.Context, _ externalaccount.SupplierOptions) (string, error) {
	return t.token(ctx)
}

// identityServer has no default key service: unsupported backends and failures
// cannot fall back to the controller's credentials. Each instance belongs to a
// single selected provider and a single reconciliation.
type identityServer struct {
	ctx     context.Context
	decrypt func(context.Context, *keyservice.DecryptRequest) ([]byte, error)
}

func (s *identityServer) Encrypt(context.Context, *keyservice.EncryptRequest) (*keyservice.EncryptResponse, error) {
	return nil, errors.New("workload identity key service supports decryption only")
}

func (s *identityServer) Decrypt(_ context.Context, req *keyservice.DecryptRequest) (*keyservice.DecryptResponse, error) {
	plaintext, err := s.decrypt(s.ctx, req)
	if err != nil {
		return nil, err
	}
	return &keyservice.DecryptResponse{Plaintext: plaintext}, nil
}

// AddWorkloadIdentity adds an isolated key service before the first decryption.
func (d *SOPSDecryptor) AddWorkloadIdentity(ctx context.Context, c client.Client, spec *sopsv1alpha1.SopsProviderSpec) error {
	if err := ValidateWorkloadIdentity(spec); err != nil {
		return err
	}
	w := spec.WorkloadIdentity
	if w == nil {
		return errors.New("workloadIdentity is required")
	}
	d.identityOnly = true
	token := identityToken{client: c, account: w.ServiceAccountRef, audience: w.Audience}
	server := &identityServer{ctx: ctx}
	httpClient := d.identityHTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	var err error
	switch {
	case w.AWS != nil:
		if token.audience == "" {
			token.audience = "sts.amazonaws.com"
		}
		server.decrypt = awsIdentityDecryptor(w.AWS, awsIdentityToken{identityToken: token, ctx: ctx}, httpClient)
	case w.Azure != nil:
		if token.audience == "" {
			token.audience = "api://AzureADTokenExchange"
		}
		server.decrypt, err = azureIdentityDecryptor(w.Azure, token, httpClient)
	case w.GCP != nil:
		if token.audience == "" {
			token.audience = "https://iam.googleapis.com/" + w.GCP.Provider
		}
		server.decrypt, err = gcpIdentityDecryptor(ctx, w.GCP, token, httpClient)
	case w.Vault != nil:
		if token.audience == "" {
			token.audience = "vault"
		}
		server.decrypt, err = vaultIdentityDecryptor(w.Vault, token)
	}
	if err != nil {
		return err
	}
	d.identityServices = append(d.identityServices, keyservice.NewCustomLocalClient(server))
	return nil
}

func awsIdentityDecryptor(w *sopsv1alpha1.AWSWorkloadIdentity, token awsIdentityToken, httpClient *http.Client) func(context.Context, *keyservice.DecryptRequest) ([]byte, error) {
	// Construct explicit SDK clients so environment and shared profiles cannot
	// replace either the identity or its STS endpoint.
	stsClient := sts.New(sts.Options{Region: w.Region, Credentials: aws.AnonymousCredentials{}, HTTPClient: httpClient})
	credentials := aws.NewCredentialsCache(stscreds.NewWebIdentityRoleProvider(stsClient, w.RoleARN, token))
	return func(ctx context.Context, req *keyservice.DecryptRequest) ([]byte, error) {
		key := req.GetKey().GetKmsKey()
		if key == nil {
			return nil, errors.New("AWS workload identity requires an AWS KMS key")
		}
		if key.GetRole() != "" && key.GetRole() != w.RoleARN {
			return nil, errors.New("SOPS metadata cannot override the workload identity AWS role")
		}
		keyARN, err := arn.Parse(key.GetArn())
		if err != nil || keyARN.Service != "kms" || keyARN.Region == "" {
			return nil, errors.New("invalid AWS KMS key ARN")
		}
		ciphertext, err := base64.StdEncoding.DecodeString(string(req.GetCiphertext()))
		if err != nil {
			return nil, errors.New("invalid AWS KMS ciphertext")
		}
		kmsClient := kms.New(kms.Options{Region: keyARN.Region, Credentials: credentials, HTTPClient: httpClient})
		result, err := kmsClient.Decrypt(ctx, &kms.DecryptInput{
			KeyId: to.Ptr(key.GetArn()), CiphertextBlob: ciphertext, EncryptionContext: key.GetContext(),
		})
		if err != nil {
			return nil, errors.New("AWS workload identity KMS decryption failed; check federation trust and key permissions")
		}
		return result.Plaintext, nil
	}
}

func azureIdentityDecryptor(w *sopsv1alpha1.AzureWorkloadIdentity, token identityToken, httpClient *http.Client) (func(context.Context, *keyservice.DecryptRequest) ([]byte, error), error) {
	credential, err := azidentity.NewClientAssertionCredential(w.TenantID, w.ClientID, token.token, &azidentity.ClientAssertionCredentialOptions{ClientOptions: azcore.ClientOptions{Transport: httpClient, Cloud: cloud.AzurePublic}})
	if err != nil {
		return nil, errors.New("cannot configure Azure workload identity")
	}
	kmsClient, err := azkeys.NewClient(w.VaultURL, credential, &azkeys.ClientOptions{ClientOptions: azcore.ClientOptions{Transport: httpClient}})
	if err != nil {
		return nil, errors.New("cannot configure Azure Key Vault client")
	}
	return func(ctx context.Context, req *keyservice.DecryptRequest) ([]byte, error) {
		key := req.GetKey().GetAzureKeyvaultKey()
		if key == nil || strings.TrimRight(key.GetVaultUrl(), "/") != strings.TrimRight(w.VaultURL, "/") {
			return nil, errors.New("Azure key does not belong to this workload identity vaultURL")
		}
		ciphertext, err := base64.RawURLEncoding.DecodeString(string(req.GetCiphertext()))
		if err != nil {
			return nil, errors.New("invalid Azure Key Vault ciphertext")
		}
		result, err := kmsClient.Decrypt(ctx, key.GetName(), key.GetVersion(), azkeys.KeyOperationParameters{
			Algorithm: to.Ptr(azkeys.EncryptionAlgorithmRSAOAEP256), Value: ciphertext,
		}, nil)
		if err != nil {
			return nil, errors.New("Azure workload identity decryption failed; check federation trust and key permissions")
		}
		return result.Result, nil
	}, nil
}

func gcpIdentityDecryptor(ctx context.Context, w *sopsv1alpha1.GCPWorkloadIdentity, token identityToken, httpClient *http.Client) (func(context.Context, *keyservice.DecryptRequest) ([]byte, error), error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, httpClient)
	conf := externalaccount.Config{
		Audience: "//iam.googleapis.com/" + w.Provider, SubjectTokenType: "urn:ietf:params:oauth:token-type:jwt",
		Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"}, SubjectTokenSupplier: token,
	}
	if w.ServiceAccount != "" {
		conf.ServiceAccountImpersonationURL = "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" + url.PathEscape(w.ServiceAccount) + ":generateAccessToken"
	}
	source, err := externalaccount.NewTokenSource(ctx, conf)
	if err != nil {
		return nil, errors.New("cannot configure GCP workload identity")
	}
	authenticatedClient := oauth2.NewClient(ctx, source)
	authenticatedClient.Timeout = httpClient.Timeout
	authenticatedClient.CheckRedirect = httpClient.CheckRedirect
	return func(ctx context.Context, req *keyservice.DecryptRequest) ([]byte, error) {
		key := req.GetKey().GetGcpKmsKey()
		if key == nil {
			return nil, errors.New("GCP workload identity requires a GCP KMS key")
		}
		ciphertext, err := base64.StdEncoding.DecodeString(string(req.GetCiphertext()))
		if err != nil {
			return nil, errors.New("invalid GCP KMS ciphertext")
		}
		kmsClient, err := cloudkms.NewKeyManagementRESTClient(ctx, option.WithHTTPClient(authenticatedClient))
		if err != nil {
			return nil, errors.New("cannot create GCP workload identity KMS client")
		}
		defer kmsClient.Close()
		result, err := kmsClient.Decrypt(ctx, &kmspb.DecryptRequest{Name: key.GetResourceId(), Ciphertext: ciphertext})
		if err != nil {
			return nil, errors.New("GCP workload identity decryption failed; check federation trust and key permissions")
		}
		return result.GetPlaintext(), nil
	}, nil
}
