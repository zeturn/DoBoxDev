package workspaces

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type mcpIdentity struct {
	owner       string
	tokenExpiry time.Time
	cacheExpiry time.Time
}

func (a *Auth) mcpIdentity(ctx context.Context, token string) (mcpIdentity, bool) {
	if token == "" || a.introspectionURL == "" {
		return mcpIdentity{}, false
	}
	key := sha256.Sum256([]byte(token))
	a.introspectionMu.Lock()
	cached, ok := a.introspected[key]
	a.introspectionMu.Unlock()
	if ok && time.Now().Before(cached.cacheExpiry) {
		return cached, true
	}

	form := url.Values{"token": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.introspectionURL, strings.NewReader(form.Encode()))
	if err != nil {
		return mcpIdentity{}, false
	}
	req.SetBasicAuth(a.oauth.ClientID, a.oauth.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.client.Do(req)
	if err != nil {
		return mcpIdentity{}, false
	}
	defer resp.Body.Close()
	var claims struct {
		Active      bool            `json:"active"`
		Audience    json.RawMessage `json:"aud"`
		Subject     string          `json:"sub"`
		SubjectType string          `json:"subject_type"`
		TokenType   string          `json:"token_type"`
		Scope       string          `json:"scope"`
		Expires     int64           `json:"exp"`
		Issued      int64           `json:"iat"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if resp.StatusCode != http.StatusOK || err != nil || len(data) > 65536 || json.Unmarshal(data, &claims) != nil {
		return mcpIdentity{}, false
	}
	var audience []string
	var single string
	if json.Unmarshal(claims.Audience, &single) == nil {
		audience = []string{single}
	} else if json.Unmarshal(claims.Audience, &audience) != nil {
		return mcpIdentity{}, false
	}
	now := time.Now()
	expiry := time.Unix(claims.Expires, 0)
	if claims.Issued > 0 {
		if ceiling := time.Unix(claims.Issued, 0).Add(time.Hour); ceiling.Before(expiry) {
			expiry = ceiling
		}
	}
	if !claims.Active || !slices.Contains(audience, a.oauth.ClientID) || claims.Subject == "" ||
		(claims.SubjectType != "" && claims.SubjectType != "user") ||
		strings.EqualFold(claims.TokenType, "refresh_token") || claims.TokenType == "urn:ietf:params:oauth:token-type:refresh_token" ||
		!slices.Contains(strings.Fields(claims.Scope), "workspaces.agent") || !now.Before(expiry) {
		return mcpIdentity{}, false
	}
	if ceiling := now.Add(time.Hour); ceiling.Before(expiry) {
		expiry = ceiling
	}
	cacheExpiry := now.Add(30 * time.Second)
	if expiry.Before(cacheExpiry) {
		cacheExpiry = expiry
	}
	id := mcpIdentity{a.owner(Account{Subject: claims.Subject}), expiry, cacheExpiry}
	a.introspectionMu.Lock()
	defer a.introspectionMu.Unlock()
	if a.introspected == nil {
		a.introspected = make(map[[sha256.Size]byte]mcpIdentity)
	}
	if len(a.introspected) >= 4096 {
		for key, item := range a.introspected {
			if !now.Before(item.cacheExpiry) {
				delete(a.introspected, key)
			}
		}
	}
	if len(a.introspected) < 4096 {
		a.introspected[key] = id
	}
	return id, true
}
