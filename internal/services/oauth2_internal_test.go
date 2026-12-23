package services

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

func TestFetchOAuth2Token_DoesNotStoreTokenThatExpiresSoon(t *testing.T) {
	for _, expiresIn := range []string{"0", "30", "10"} {
		t.Run("expires_in "+expiresIn, func(t *testing.T) {
			ClearOAuth2TokenCache()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"access_token":"tok","expires_in":%s}`, expiresIn)
			}))
			t.Cleanup(server.Close)
			client := NewHTTPClient(time.Second, models.RetryConfig{MaxAttempts: 1}, models.TLSConfig{}, lib.NewLogger(lib.LogLevelError))

			token, err := FetchOAuth2Token(context.Background(), server.URL, "id", "secret", client)

			require.NoError(t, err)
			assert.Equal(t, "tok", token)
			assert.Empty(t, oauth2TokenCache.entries)
		})
	}
}
