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
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Config contains only metadata needed to acquire a fresh subject token.
type Config struct {
	Provider  string
	Issuer    string
	Scope     string
	TokenFile string
	TokenEnv  string
	Audience  string
}

// SubjectTokenSource retrieves an external JWT using the current request context.
type SubjectTokenSource func(context.Context) (*oauth2.Token, error)

func secureURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("expected an HTTPS endpoint without credentials or fragments")
	}
	return u, nil
}

// Read unverified claims only for refresh scheduling. The Cloud API authenticates the JWT.
func jwtExpiry(raw string) (time.Time, error) {
	invalid := errors.New("expected a signed JWT with a numeric exp claim; check the workload token source")
	parts := strings.SplitN(raw, ".", 4)
	if len(parts) != 3 || parts[2] == "" {
		return time.Time{}, invalid
	}
	var header struct {
		Alg string
	}
	var claims struct {
		Exp int64
	}
	h, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(h, &header) != nil || header.Alg == "" || strings.EqualFold(header.Alg, "none") {
		return time.Time{}, invalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.Exp <= 0 {
		return time.Time{}, invalid
	}
	if _, err := base64.RawURLEncoding.DecodeString(parts[2]); err != nil {
		return time.Time{}, invalid
	}
	expiry := time.Unix(claims.Exp, 0)
	if !expiry.After(time.Now()) {
		return time.Time{}, fmt.Errorf("workload JWT expired at %s; renew the token at its source", expiry.UTC().Format(time.RFC3339))
	}
	return expiry, nil
}
