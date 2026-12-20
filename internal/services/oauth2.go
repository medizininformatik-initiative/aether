package services

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// oauth2CacheKey identifies a cached token by the credentials used to obtain it.
// Different issuers or clients must never share a token.
type oauth2CacheKey struct {
	issuerURI string
	clientID  string
}

type oauth2CacheEntry struct {
	token     string
	expiresAt time.Time
}

// oauth2TokenCache stores cached OAuth2 tokens per (issuerURI, clientID) to avoid
// fetching a new token for every request. Thread-safe for concurrent access.
var oauth2TokenCache = struct {
	sync.RWMutex
	entries map[oauth2CacheKey]oauth2CacheEntry
}{entries: make(map[oauth2CacheKey]oauth2CacheEntry)}

// oauth2TokenEndpoints stores the token endpoint of each issuer, so that one run
// sends one discovery request for each issuer.
var oauth2TokenEndpoints = struct {
	sync.RWMutex
	entries map[string]string
}{entries: make(map[string]string)}

// oauth2TokenResponse represents the response from an OAuth2 token endpoint
type oauth2TokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"` // Token lifetime in seconds
	TokenType   string `json:"token_type"`
}

// FetchOAuth2Token retrieves an access token using the OAuth2 client credentials flow.
// The token endpoint comes from {issuer_uri}/.well-known/openid-configuration.
func FetchOAuth2Token(ctx context.Context, issuerURI, clientID, clientSecret string, httpClient *HTTPClient) (string, error) {
	cacheKey := oauth2CacheKey{issuerURI: issuerURI, clientID: clientID}

	// Check cache first
	oauth2TokenCache.RLock()
	if entry, ok := oauth2TokenCache.entries[cacheKey]; ok && entry.token != "" && time.Now().Before(entry.expiresAt) {
		oauth2TokenCache.RUnlock()
		return entry.token, nil
	}
	oauth2TokenCache.RUnlock()

	tokenURL, err := discoverTokenEndpoint(ctx, issuerURI, httpClient)
	if err != nil {
		return "", err
	}

	// Build request body
	data := url.Values{}
	data.Set("grant_type", "client_credentials")
	data.Set("client_id", clientID)
	data.Set("client_secret", clientSecret)

	// Create request
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(data.Encode()))
	if err != nil {
		return "", fmt.Errorf("failed to create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	// Execute request
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("token request failed with status %d: %s", resp.StatusCode, string(body))
	}

	// Parse response
	var tokenResp oauth2TokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
		return "", fmt.Errorf("failed to parse token response: %w", err)
	}

	if tokenResp.AccessToken == "" {
		return "", fmt.Errorf("token response missing access_token")
	}

	// Cache the token with a small buffer before expiration (30 seconds)
	entry := oauth2CacheEntry{token: tokenResp.AccessToken}
	if tokenResp.ExpiresIn > 30 {
		entry.expiresAt = time.Now().Add(time.Duration(tokenResp.ExpiresIn-30) * time.Second)
	} else {
		// Token expires very soon, don't cache
		entry.expiresAt = time.Now()
	}
	oauth2TokenCache.Lock()
	oauth2TokenCache.entries[cacheKey] = entry
	oauth2TokenCache.Unlock()

	return tokenResp.AccessToken, nil
}

func discoverTokenEndpoint(ctx context.Context, issuerURI string, httpClient *HTTPClient) (string, error) {
	oauth2TokenEndpoints.RLock()
	endpoint, ok := oauth2TokenEndpoints.entries[issuerURI]
	oauth2TokenEndpoints.RUnlock()
	if ok {
		return endpoint, nil
	}

	discoveryURL := strings.TrimSuffix(issuerURI, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create discovery request %s: %w", discoveryURL, err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("discovery request %s failed: %w", discoveryURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("discovery request %s failed with status %d: %s", discoveryURL, resp.StatusCode, string(body))
	}

	var doc struct {
		TokenEndpoint string `json:"token_endpoint"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return "", fmt.Errorf("failed to parse discovery document %s: %w", discoveryURL, err)
	}
	if doc.TokenEndpoint == "" {
		return "", fmt.Errorf("discovery document %s has no token_endpoint", discoveryURL)
	}

	oauth2TokenEndpoints.Lock()
	oauth2TokenEndpoints.entries[issuerURI] = doc.TokenEndpoint
	oauth2TokenEndpoints.Unlock()
	return doc.TokenEndpoint, nil
}

// ClearOAuth2TokenCache clears all cached OAuth2 tokens and token endpoints (useful for testing)
func ClearOAuth2TokenCache() {
	oauth2TokenEndpoints.Lock()
	oauth2TokenEndpoints.entries = make(map[string]string)
	oauth2TokenEndpoints.Unlock()
	oauth2TokenCache.Lock()
	oauth2TokenCache.entries = make(map[oauth2CacheKey]oauth2CacheEntry)
	oauth2TokenCache.Unlock()
}
