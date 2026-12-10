package services

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func errorResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusBadRequest,
		Status:     "400 Bad Request",
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestClassifyHTTPResponse_KeepsBodyAtLimit(t *testing.T) {
	body := strings.Repeat("x", maxErrorBodyBytes)

	err := classifyHTTPResponse("DIMP", errorResponse(body))

	assert.Equal(t, body, err.Body)
}
