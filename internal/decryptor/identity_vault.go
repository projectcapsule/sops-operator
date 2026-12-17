// Copyright 2024-2025 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package decryptor

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/getsops/sops/v3/keyservice"
	sopsv1alpha1 "github.com/peak-scale/sops-operator/api/v1alpha1"
)

func vaultIdentityDecryptor(w *sopsv1alpha1.VaultWorkloadIdentity, token identityToken) (func(context.Context, *keyservice.DecryptRequest) ([]byte, error), error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if w.CABundle != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(w.CABundle)) {
			return nil, errors.New("invalid Vault workload identity caBundle")
		}
		transport.TLSClientConfig.RootCAs = pool
	}
	httpClient := &http.Client{
		Transport: transport, Timeout: 30 * time.Second,
		// Never forward a JWT or Vault token to a redirected destination.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	address := strings.TrimRight(w.Address, "/")
	mount := w.Mount
	if mount == "" {
		mount = "kubernetes"
	}
	return func(ctx context.Context, req *keyservice.DecryptRequest) ([]byte, error) {
		defer transport.CloseIdleConnections()
		key := req.GetKey().GetVaultKey()
		if key == nil || strings.TrimRight(key.GetVaultAddress(), "/") != address {
			return nil, errors.New("Vault key does not belong to this workload identity address")
		}
		// Metadata is supplied by the tenant. Reject path traversal before
		// authenticating or sending credentials, including encoded segments.
		if !validTransitPath(key.GetEnginePath()) || !validTransitPath(key.GetKeyName()) || strings.Contains(key.GetKeyName(), "/") {
			return nil, errors.New("invalid Vault transit engine path or key name")
		}
		jwt, err := token.token(ctx)
		if err != nil {
			return nil, err
		}
		var login struct {
			Auth struct {
				ClientToken string `json:"client_token"`
			} `json:"auth"`
		}
		if err := vaultIdentityPost(ctx, httpClient, address+"/v1/auth/"+mount+"/login", w.Namespace, "", map[string]string{
			"role": w.Role, "jwt": jwt,
		}, &login); err != nil {
			return nil, fmt.Errorf("Vault Kubernetes login failed: %w", err)
		}
		if login.Auth.ClientToken == "" {
			return nil, errors.New("Vault Kubernetes login returned no token")
		}
		var decrypted struct {
			Data struct {
				Plaintext string `json:"plaintext"`
			} `json:"data"`
		}
		endpoint := address + "/v1/" + key.GetEnginePath() + "/decrypt/" + url.PathEscape(key.GetKeyName())
		if err := vaultIdentityPost(ctx, httpClient, endpoint, w.Namespace, login.Auth.ClientToken, map[string]string{
			"ciphertext": string(req.GetCiphertext()),
		}, &decrypted); err != nil {
			return nil, fmt.Errorf("Vault transit decryption failed: %w", err)
		}
		plaintext, err := base64.StdEncoding.DecodeString(decrypted.Data.Plaintext)
		if err != nil || len(plaintext) == 0 {
			return nil, errors.New("Vault transit returned invalid plaintext")
		}
		return plaintext, nil
	}, nil
}

func validTransitPath(path string) bool {
	if path == "" {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		for _, r := range segment {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
				return false
			}
		}
	}
	return true
}

func vaultIdentityPost(ctx context.Context, c *http.Client, endpoint, namespace, token string, body map[string]string, result any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return errors.New("cannot encode Vault request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return errors.New("cannot create Vault request")
	}
	req.Header.Set("Content-Type", "application/json")
	if namespace != "" {
		req.Header.Set("X-Vault-Namespace", namespace)
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	resp, err := c.Do(req)
	if err != nil {
		return errors.New("Vault request failed; check connectivity and TLS trust")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Server bodies can echo credentials. Only the status is safe to expose.
		return fmt.Errorf("Vault returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result); err != nil {
		return errors.New("invalid Vault response")
	}
	return nil
}
