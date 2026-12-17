package models_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/medizininformatik-initiative/aether/internal/models"
)

func TestIgnoredS3AuthKeys(t *testing.T) {
	tests := []struct {
		name string
		send models.SendConfig
		want []string
	}{
		{
			name: "basic auth is used",
			send: models.SendConfig{SendAs: models.SendModeS3Upload, Auth: models.AuthConfig{Username: "u", Password: "p"}},
		},
		{
			name: "no auth",
			send: models.SendConfig{SendAs: models.SendModeS3Upload},
		},
		{
			name: "oauth2 keys are ignored",
			send: models.SendConfig{SendAs: models.SendModeS3Upload, Auth: models.AuthConfig{
				OAuthIssuerURI: "https://i", OAuthClientID: "id", OAuthClientSecret: "s",
			}},
			want: []string{"oauth_issuer_uri", "oauth_client_id", "oauth_client_secret"},
		},
		{
			name: "api key keys are ignored",
			send: models.SendConfig{SendAs: models.SendModeS3Upload, Auth: models.AuthConfig{APIKey: "k", APIKeyHeader: "x-h"}},
			want: []string{"api_key", "api_key_header"},
		},
		{
			name: "basic auth with api key names only the api key",
			send: models.SendConfig{SendAs: models.SendModeS3Upload, Auth: models.AuthConfig{Username: "u", Password: "p", APIKey: "k"}},
			want: []string{"api_key"},
		},
		{
			name: "other send modes use the keys",
			send: models.SendConfig{SendAs: models.SendModeTransferLoad, Auth: models.AuthConfig{APIKey: "k"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.send.IgnoredS3AuthKeys())
		})
	}
}
