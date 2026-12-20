package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
)

func newOIDCServer(t *testing.T, tokenPath string, discoveries, tokens *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var server *httptest.Server
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		discoveries.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issuer":"` + server.URL + `","token_endpoint":"` + server.URL + tokenPath + `"}`))
	})
	mux.HandleFunc(tokenPath, func(w http.ResponseWriter, r *http.Request) {
		tokens.Add(1)
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "client_credentials", r.Form.Get("grant_type"))
		assert.Equal(t, "test-secret", r.Form.Get("client_secret"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"test-token-123","token_type":"Bearer","expires_in":3600}`))
	})
	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestFetchOAuth2Token_UsesTokenEndpointFromDiscovery(t *testing.T) {
	services.ClearOAuth2TokenCache()
	var discoveries, tokens atomic.Int32
	server := newOIDCServer(t, "/oauth2/v2/token", &discoveries, &tokens)
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	token, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)

	require.NoError(t, err)
	assert.Equal(t, "test-token-123", token)
	assert.EqualValues(t, 1, tokens.Load())
}

func TestFetchOAuth2Token_KeycloakPathWorksThroughDiscovery(t *testing.T) {
	services.ClearOAuth2TokenCache()
	var discoveries, tokens atomic.Int32
	server := newOIDCServer(t, "/protocol/openid-connect/token", &discoveries, &tokens)
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	token, err := services.FetchOAuth2Token(context.Background(), server.URL+"/", "test-client", "test-secret", httpClient)

	require.NoError(t, err)
	assert.Equal(t, "test-token-123", token)
}

func TestFetchOAuth2Token_OneDiscoveryRequestForEachIssuer(t *testing.T) {
	services.ClearOAuth2TokenCache()
	var discoveries, tokens atomic.Int32
	server := newOIDCServer(t, "/token", &discoveries, &tokens)
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	for _, clientID := range []string{"test-client", "other-client"} {
		_, err := services.FetchOAuth2Token(context.Background(), server.URL, clientID, "test-secret", httpClient)
		require.NoError(t, err)
	}

	assert.EqualValues(t, 1, discoveries.Load())
	assert.EqualValues(t, 2, tokens.Load())
}

func TestFetchOAuth2Token_DiscoveryFailureNamesDiscoveryURL(t *testing.T) {
	services.ClearOAuth2TokenCache()
	var tokenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		tokenCalls.Add(1)
	}))
	defer server.Close()
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	_, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)

	require.Error(t, err)
	assert.Contains(t, err.Error(), server.URL+"/.well-known/openid-configuration")
	assert.Zero(t, tokenCalls.Load())
}

func TestFetchOAuth2Token_DiscoveryWithoutTokenEndpointFails(t *testing.T) {
	services.ClearOAuth2TokenCache()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"issuer":"x"}`))
	}))
	defer server.Close()
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	_, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "token_endpoint")
}

func TestFetchOAuth2Token_EndsWhenContextEnds(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer server.Close()
	defer close(release)
	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(30*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := services.FetchOAuth2Token(ctx, server.URL, "test-client", "test-secret", httpClient)

	require.Error(t, err)
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestFetchOAuth2Token_CacheHit(t *testing.T) {
	// Clear cache before test
	services.ClearOAuth2TokenCache()

	requestCount := 0
	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"cached-token","token_type":"Bearer","expires_in":3600}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	// First request - should hit the server
	token1, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "cached-token", token1)
	assert.Equal(t, 1, requestCount)

	// Second request - should use cache
	token2, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "cached-token", token2)
	assert.Equal(t, 1, requestCount) // Still 1, cache was used
}

func TestFetchOAuth2Token_DifferentIssuersNoCollision(t *testing.T) {
	services.ClearOAuth2TokenCache()

	serverA := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"token-A","token_type":"Bearer","expires_in":3600}`))
	}))
	defer serverA.Close()

	serverB := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"token-B","token_type":"Bearer","expires_in":3600}`))
	}))
	defer serverB.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	tokenA, err := services.FetchOAuth2Token(context.Background(), serverA.URL, "client-a", "secret-a", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "token-A", tokenA)

	// Second issuer within the first token's expiry window must not receive A's token.
	tokenB, err := services.FetchOAuth2Token(context.Background(), serverB.URL, "client-b", "secret-b", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "token-B", tokenB)
}

func TestFetchOAuth2Token_DifferentClientsSameIssuerNoCollision(t *testing.T) {
	services.ClearOAuth2TokenCache()

	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"token-` + r.Form.Get("client_id") + `","token_type":"Bearer","expires_in":3600}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	token1, err := services.FetchOAuth2Token(context.Background(), server.URL, "client-one", "secret", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "token-client-one", token1)

	token2, err := services.FetchOAuth2Token(context.Background(), server.URL, "client-two", "secret", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "token-client-two", token2)
}

func TestFetchOAuth2Token_ConcurrentSameKey(t *testing.T) {
	services.ClearOAuth2TokenCache()

	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"concurrent-token","token_type":"Bearer","expires_in":3600}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	const goroutines = 20
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			token, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
			assert.NoError(t, err)
			assert.Equal(t, "concurrent-token", token)
		}()
	}
	wg.Wait()
}

func TestFetchOAuth2Token_HTTPError(t *testing.T) {
	// Clear cache before test
	services.ClearOAuth2TokenCache()

	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"Client authentication failed"}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	_, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
}

func TestFetchOAuth2Token_InvalidJSON(t *testing.T) {
	// Clear cache before test
	services.ClearOAuth2TokenCache()

	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{invalid json}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	_, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse token response")
}

func TestFetchOAuth2Token_MissingAccessToken(t *testing.T) {
	// Clear cache before test
	services.ClearOAuth2TokenCache()

	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Response without access_token
		_, _ = w.Write([]byte(`{"token_type":"Bearer","expires_in":3600}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	_, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing access_token")
}

func TestFetchOAuth2Token_ShortExpiresIn(t *testing.T) {
	// Clear cache before test
	services.ClearOAuth2TokenCache()

	requestCount := 0
	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Token that expires in less than 30 seconds - should not be cached
		_, _ = w.Write([]byte(`{"access_token":"short-lived-token","token_type":"Bearer","expires_in":20}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	// First request
	token1, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "short-lived-token", token1)
	assert.Equal(t, 1, requestCount)

	// Second request - should NOT use cache because token expires too soon
	token2, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "short-lived-token", token2)
	assert.Equal(t, 2, requestCount) // Request count increased, cache was not used
}

// TestFetchOAuth2Token_CacheExpiresThirtySecondsEarly uses a lifetime of 31
// seconds, so the cached token must expire after one second.
func TestFetchOAuth2Token_CacheExpiresThirtySecondsEarly(t *testing.T) {
	services.ClearOAuth2TokenCache()

	requestCount := 0
	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok","token_type":"Bearer","expires_in":31}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)
	fetch := func() {
		_, err := services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)
		require.NoError(t, err)
	}

	fetch()
	fetch()
	assert.Equal(t, 1, requestCount, "the token must come from the cache before it expires")

	time.Sleep(1100 * time.Millisecond)
	fetch()
	assert.Equal(t, 2, requestCount, "the cached token must expire 30 seconds before expires_in")
}

func TestFetchOAuth2Token_TrailingSlashInIssuerURI(t *testing.T) {
	// Clear cache before test
	services.ClearOAuth2TokenCache()

	var receivedPath string
	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"token","token_type":"Bearer","expires_in":3600}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	// Issuer URI with trailing slash
	_, err := services.FetchOAuth2Token(context.Background(), server.URL+"/", "test-client", "test-secret", httpClient)
	require.NoError(t, err)
	// Should not have double slashes
	assert.Equal(t, "/protocol/openid-connect/token", receivedPath)
}

func TestClearOAuth2TokenCache(t *testing.T) {
	// First, populate the cache
	services.ClearOAuth2TokenCache()

	server := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"token-to-clear","token_type":"Bearer","expires_in":3600}`))
	}))
	defer server.Close()

	logger := lib.NewLogger(lib.LogLevelError)
	httpClient := services.NewHTTPClient(5*time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, logger)

	// Populate cache
	_, _ = services.FetchOAuth2Token(context.Background(), server.URL, "test-client", "test-secret", httpClient)

	// Clear cache
	services.ClearOAuth2TokenCache()

	// Next request should hit the server again (cache was cleared)
	requestCount := 0
	server2 := newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"new-token","token_type":"Bearer","expires_in":3600}`))
	}))
	defer server2.Close()

	token, err := services.FetchOAuth2Token(context.Background(), server2.URL, "test-client", "test-secret", httpClient)
	require.NoError(t, err)
	assert.Equal(t, "new-token", token)
	assert.Equal(t, 1, requestCount) // Server was called because cache was cleared
}

// oauthTokenServer returns a token endpoint that replies with the given HTTP
// statuses in sequence, repeating the last one for any further calls. A 200 is
// answered with a short-lived (uncacheable) token so each request re-fetches.
// Shared by the client auth-failure tests (TORCH, DoFHIRJSON).
func oauthTokenServer(statuses ...int) *httptest.Server {
	var n int32
	return newTokenServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(atomic.AddInt32(&n, 1)) - 1
		status := statuses[len(statuses)-1]
		if i < len(statuses) {
			status = statuses[i]
		}
		if status == http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":0,"token_type":"Bearer"}`))
			return
		}
		w.WriteHeader(status)
	}))
}

func newTokenServer(next http.Handler) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/openid-configuration" {
			_, _ = w.Write([]byte(`{"token_endpoint":"http://` + r.Host + `/protocol/openid-connect/token"}`))
			return
		}
		next.ServeHTTP(w, r)
	}))
}
