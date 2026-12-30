// Copyright 2026 StreamNative, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// oauthSubjectSource sends client credentials only to the external IdP.
func (w Config) oauthSubjectSource(client *http.Client) (SubjectTokenSource, error) {
	issuer, err := secureURL(w.Issuer)
	if err != nil || issuer.RawQuery != "" || issuer.ForceQuery {
		return nil, errors.New("oauth2 requires an HTTPS issuer without credentials, query or fragment")
	}
	return func(ctx context.Context) (*oauth2.Token, error) {
		id, secret := os.Getenv("STREAMNATIVE_OIDC_CLIENT_ID"), os.Getenv("STREAMNATIVE_OIDC_CLIENT_SECRET")
		if strings.TrimSpace(id) == "" || secret == "" {
			return nil, errors.New("set STREAMNATIVE_OIDC_CLIENT_ID and STREAMNATIVE_OIDC_CLIENT_SECRET for oauth2")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(w.Issuer, "/")+"/.well-known/openid-configuration", nil)
		if err != nil {
			return nil, errors.New("invalid OAuth2 discovery endpoint")
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("external OAuth2 discovery failed; check the issuer URL and connectivity")
		}
		var doc struct {
			TokenEndpoint string   `json:"token_endpoint"`
			Issuer        string   `json:"issuer"`
			AuthMethods   []string `json:"token_endpoint_auth_methods_supported"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || err != nil {
			return nil, errors.New("external OAuth2 discovery failed; check the issuer URL and metadata")
		}
		if doc.Issuer != w.Issuer {
			return nil, errors.New("external OAuth2 discovery issuer does not match the configured issuer")
		}
		if _, err := secureURL(doc.TokenEndpoint); err != nil {
			return nil, errors.New("external OAuth2 discovery requires an HTTPS token_endpoint")
		}
		cfg := clientcredentials.Config{
			ClientID:     id,
			ClientSecret: secret,
			TokenURL:     doc.TokenEndpoint,
			Scopes:       strings.Fields(w.Scope),
			AuthStyle:    oauth2.AuthStyleInHeader,
		}
		if doc.AuthMethods != nil && !slices.Contains(doc.AuthMethods, "client_secret_basic") {
			if !slices.Contains(doc.AuthMethods, "client_secret_post") {
				return nil, errors.New("external OAuth2 issuer does not support client_secret_basic or client_secret_post")
			}
			cfg.AuthStyle = oauth2.AuthStyleInParams
		}
		if w.Audience != "" {
			cfg.EndpointParams = url.Values{"audience": {w.Audience}}
		}
		// Let the workload cache manage expiry and invalidation across requests.
		result, err := cfg.Token(context.WithValue(ctx, oauth2.HTTPClient, client))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("external OAuth2 client credentials request failed; check credentials, scope and audience")
		}
		// The OAuth2 library maps both a missing expires_in and zero to a zero Expiry.
		if ttl := result.Extra("expires_in"); result.Expiry.IsZero() && ttl != nil && ttl != "" {
			return nil, errors.New("external OAuth2 access token has no remaining lifetime")
		}
		return result, nil
	}, nil
}
