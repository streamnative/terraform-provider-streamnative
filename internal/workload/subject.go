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
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"cloud.google.com/go/auth/credentials"
	"cloud.google.com/go/auth/credentials/idtoken"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"golang.org/x/oauth2"
)

const EnvOIDCToken = "STREAMNATIVE_OIDC_TOKEN"

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type rawJWTSource func(context.Context) (string, error)

func (w Config) subjectSource(client *http.Client) (SubjectTokenSource, error) {
	if w.TokenFile != "" && w.Provider != "" {
		return nil, errors.New("choose only one OIDC token source")
	}
	if w.TokenEnv != "" && w.Provider != "env" {
		return nil, errors.New("token environment variable requires the env provider")
	}
	if w.Provider == "oauth2" {
		return w.oauthSubjectSource(client)
	}
	source, err := w.rawSource(client)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (*oauth2.Token, error) {
		raw, err := source(ctx)
		if err != nil {
			return nil, err
		}
		return &oauth2.Token{AccessToken: raw}, nil
	}, nil
}

func (w Config) rawSource(client *http.Client) (rawJWTSource, error) {
	if w.Issuer != "" || w.Scope != "" {
		return nil, errors.New("OIDC issuer and scope require the oauth2 provider")
	}
	if w.TokenFile != "" {
		return func(context.Context) (string, error) {
			b, err := os.ReadFile(w.TokenFile)
			if err != nil {
				return "", fmt.Errorf("read OIDC token file: %w", err)
			}
			return string(b), nil
		}, nil
	}
	if (w.Provider == "aws" || w.Provider == "azure" || w.Provider == "github") && strings.TrimSpace(w.Audience) == "" {
		return nil, errors.New("OIDC audience is required for the selected provider")
	}
	switch w.Provider {
	case "env":
		name := w.TokenEnv
		if name == "" {
			name = EnvOIDCToken
		} else if !envNamePattern.MatchString(name) {
			return nil, errors.New("expected an environment variable name, not a token or shell expansion")
		}
		return func(context.Context) (string, error) {
			raw := os.Getenv(name)
			if strings.TrimSpace(raw) == "" {
				return "", fmt.Errorf("OIDC token environment variable %s is unset or empty", name)
			}
			return raw, nil
		}, nil
	case "github":
		return func(ctx context.Context) (string, error) { return githubToken(ctx, client, w.Audience) }, nil
	case "aws":
		return lazySource(func(ctx context.Context) (rawJWTSource, error) {
			return awsSource(ctx, w.Audience)
		}), nil
	case "azure":
		return lazySource(func(context.Context) (rawJWTSource, error) {
			return azureSource(w.Audience)
		}), nil
	case "gcp":
		return lazySource(func(context.Context) (rawJWTSource, error) {
			return googleSource(client, w.Audience)
		}), nil
	default:
		return nil, errors.New("select an OIDC token file or a supported provider (aws, gcp, azure, github, env, oauth2)")
	}
}

// The token cache serializes calls. Retry initialization on the next request if it fails.
func lazySource(init func(context.Context) (rawJWTSource, error)) rawJWTSource {
	var source rawJWTSource
	return func(ctx context.Context) (string, error) {
		if source == nil {
			s, err := init(ctx)
			if err != nil {
				return "", err
			}
			source = s
		}
		return source(ctx)
	}
}

func awsSource(ctx context.Context, audience string) (rawJWTSource, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, errors.New("load AWS configuration; check region and IAM role")
	}
	client := sts.NewFromConfig(cfg)
	return func(ctx context.Context) (string, error) {
		out, err := client.GetWebIdentityToken(ctx, &sts.GetWebIdentityTokenInput{
			Audience: []string{audience}, SigningAlgorithm: aws.String("RS256"), DurationSeconds: aws.Int32(900),
		})
		if err != nil {
			return "", errors.New("AWS GetWebIdentityToken failed; check outbound identity federation and sts:GetWebIdentityToken permission")
		}
		return aws.ToString(out.WebIdentityToken), nil
	}, nil
}

func azureSource(audience string) (rawJWTSource, error) {
	var opts azidentity.ManagedIdentityCredentialOptions
	if id := os.Getenv("AZURE_CLIENT_ID"); id != "" {
		opts.ID = azidentity.ClientID(id)
	}
	c, err := azidentity.NewManagedIdentityCredential(&opts)
	if err != nil {
		return nil, errors.New("initialize Azure managed identity; check AZURE_CLIENT_ID")
	}
	request := policy.TokenRequestOptions{Scopes: []string{strings.TrimSuffix(audience, "/") + "/.default"}}
	return func(ctx context.Context) (string, error) {
		t, err := c.GetToken(ctx, request)
		if err != nil {
			return "", errors.New("obtain Azure managed identity token; check identity and application audience")
		}
		return t.Token, nil
	}, nil
}

func githubToken(ctx context.Context, client *http.Client, audience string) (string, error) {
	u, err := secureURL(os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"))
	bearer := os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
	if err != nil || bearer == "" {
		return "", errors.New("GitHub Actions OIDC unavailable; grant id-token: write")
	}
	q := u.Query()
	q.Set("audience", audience)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", errors.New("invalid GitHub Actions OIDC request")
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	res, err := client.Do(req)
	if err != nil {
		return "", errors.New("GitHub Actions OIDC request failed")
	}
	defer res.Body.Close()
	var token struct {
		Value string `json:"value"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&token) != nil {
		return "", errors.New("GitHub Actions OIDC failed; check id-token: write")
	}
	return token.Value, nil
}

// googleSource keeps the SDK's workload identity flow and also supports
// authorized_user ADC, whose ID token is audience-bound to its OAuth client.
func googleSource(client *http.Client, audience string) (rawJWTSource, error) {
	if audience != "" {
		creds, err := idtoken.NewCredentials(&idtoken.Options{Audience: audience})
		if err == nil {
			return func(ctx context.Context) (string, error) {
				token, err := creds.Token(ctx)
				if err != nil {
					return "", errors.New("obtain Google ID token; check service account and audience")
				}
				return token.Value, nil
			}, nil
		}
	}
	adc, err := credentials.DetectDefault(&credentials.DetectOptions{Client: client, Scopes: []string{"openid"}})
	if err != nil {
		return nil, errors.New("load Google ADC; check GOOGLE_APPLICATION_CREDENTIALS or run gcloud auth application-default login")
	}
	var user struct {
		Type     credentials.CredType `json:"type"`
		ClientID string               `json:"client_id"`
	}
	if json.Unmarshal(adc.JSON(), &user) != nil || user.Type != credentials.AuthorizedUser || user.ClientID == "" {
		return nil, errors.New("Google workload credentials require a supported service account and an OIDC audience")
	}
	if audience != "" && audience != user.ClientID {
		return nil, errors.New("Google user ADC only supports its OAuth client ID as audience; omit the audience or use a service account for a custom audience")
	}
	return func(ctx context.Context) (string, error) {
		token, err := adc.Token(ctx)
		if err != nil {
			return "", errors.New("refresh Google user ADC; check connectivity or run gcloud auth application-default login")
		}
		raw := token.MetadataString("id_token")
		if raw == "" {
			return "", errors.New("Google user ADC returned no ID token; sign in again with the openid scope")
		}
		claims, err := idtoken.Validate(ctx, raw, user.ClientID)
		if err != nil || claims.Subject == "" || (claims.Issuer != "https://accounts.google.com" && claims.Issuer != "accounts.google.com") {
			return "", errors.New("cannot verify Google user ID token; check ADC and access to Google signing keys")
		}
		return raw, nil
	}, nil
}
