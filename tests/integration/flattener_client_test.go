package integration

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/services"
	"github.com/medizininformatik-initiative/aether/internal/services/servicestest"
)

// Test helpers for flattener client tests

func newTestFlatteningConfig(serverURL string) models.FlatteningConfig {
	return models.FlatteningConfig{
		ServiceURL: serverURL,
		Timeout:    30 * time.Second,
	}
}

// noRetryConfig returns a retry config that does not retry (1 attempt).
func noRetryConfig() models.RetryConfig {
	return models.RetryConfig{
		MaxAttempts:      1,
		InitialBackoffMs: 1,
		MaxBackoffMs:     1,
	}
}

// fastRetryConfig returns a retry config with fast backoff for testing.
func fastRetryConfig(maxAttempts int) models.RetryConfig {
	return models.RetryConfig{
		MaxAttempts:      maxAttempts,
		InitialBackoffMs: 1,
		MaxBackoffMs:     10,
	}
}

func newTestViewDefinition(name, resource string) models.ViewDefinition {
	return models.ViewDefinition{
		ResourceType: "https://sql-on-fhir.org/ig/StructureDefinition/ViewDefinition",
		Name:         name,
		Status:       "draft",
		Resource:     resource,
		Select:       []models.SelectClause{},
	}
}

// newTestViewDefinitionWithColumns builds a ViewDefinition whose select clause
// contains one column per name, so the client can map NDJSON objects to rows.
func newTestViewDefinitionWithColumns(name, resource string, columns ...string) models.ViewDefinition {
	cols := make([]models.ColumnDefinition, len(columns))
	for i, col := range columns {
		cols[i] = models.ColumnDefinition{Name: col, Path: col}
	}
	viewDef := newTestViewDefinition(name, resource)
	viewDef.Select = []models.SelectClause{{Column: cols}}
	return viewDef
}

func newTestResources(ids ...string) []json.RawMessage {
	resources := make([]json.RawMessage, len(ids))
	for i, id := range ids {
		resources[i] = json.RawMessage(`{"resourceType":"Patient","id":"` + id + `"}`)
	}
	return resources
}

func TestFlattenerClient_Flatten_SendsRawResourcesVerbatim(t *testing.T) {
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
	resources := []json.RawMessage{
		json.RawMessage(`{"resourceType":"Patient","id":"1","note":"a b"}`),
		json.RawMessage(`{"id":"2","resourceType":"Patient","n":1.50}`),
	}

	_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), resources)
	require.NoError(t, err)

	var params struct {
		Parameter []struct {
			Name     string          `json:"name"`
			Resource json.RawMessage `json:"resource"`
		} `json:"parameter"`
	}
	require.NoError(t, json.Unmarshal(body, &params))
	require.Len(t, params.Parameter, 3)
	assert.Equal(t, "viewDefinition", params.Parameter[0].Name)
	for i, r := range resources {
		assert.Equal(t, "resources", params.Parameter[i+1].Name)
		assert.Equal(t, string(r), string(params.Parameter[i+1].Resource))
	}
}

func TestFlattenerClient_Flatten(t *testing.T) {
	t.Run("successful flatten returns rows in ViewDefinition column order", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/fhir/ViewDefinition/$run", r.URL.Path)
			assert.Equal(t, "ndjson", r.URL.Query().Get("_format"))
			assert.Equal(t, "POST", r.Method)
			assert.Equal(t, "application/fhir+json", r.Header.Get("Content-Type"))
			assert.Equal(t, "application/x-ndjson", r.Header.Get("Accept"))

			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1","given":"John","family":"Doe"}` + "\n" +
				`{"family":"Smith","given":"Jane","id":"2"}` + "\n"))
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		viewDef := newTestViewDefinitionWithColumns("TestView", "Patient", "id", "given", "family")
		resources := newTestResources("1", "2")

		rows, err := client.Flatten(viewDef, resources)
		require.NoError(t, err)
		assert.Equal(t, [][]string{
			{"1", "John", "Doe"},
			{"2", "Jane", "Smith"},
		}, rows)
	})

	t.Run("hostile free text survives verbatim", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1","note":"He said \"hi\", then C:\\path\nnew line, lone \\ backslash, =formula"}` + "\n"))
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		viewDef := newTestViewDefinitionWithColumns("TestView", "Observation", "id", "note")

		rows, err := client.Flatten(viewDef, newTestResources("1"))
		require.NoError(t, err)
		assert.Equal(t, [][]string{
			{"1", "He said \"hi\", then C:\\path\nnew line, lone \\ backslash, =formula"},
		}, rows)
	})

	t.Run("missing column becomes empty cell, not a shift", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1","family":"Doe"}` + "\n"))
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		viewDef := newTestViewDefinitionWithColumns("TestView", "Patient", "id", "given", "family")

		rows, err := client.Flatten(viewDef, newTestResources("1"))
		require.NoError(t, err)
		// "given" is absent from the object: its cell stays empty and
		// "family" stays in its own column.
		assert.Equal(t, [][]string{{"1", "", "Doe"}}, rows)
	})

	t.Run("rows with different missing columns stay aligned", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1","family":"Doe"}` + "\n" + `{"id":"2","given":"Jane"}` + "\n"))
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		viewDef := newTestViewDefinitionWithColumns("TestView", "Patient", "id", "given", "family")

		rows, err := client.Flatten(viewDef, newTestResources("1", "2"))
		require.NoError(t, err)
		assert.Equal(t, [][]string{
			{"1", "", "Doe"},
			{"2", "Jane", ""},
		}, rows)
	})

	t.Run("non-object NDJSON line returns parse error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("42\n"))
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		viewDef := newTestViewDefinitionWithColumns("TestView", "Patient", "id")

		_, err := client.Flatten(viewDef, newTestResources("1"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to parse NDJSON from flattener")
	})

	t.Run("parse error names the malformed row", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"1"}` + "\n" + "42\n"))
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		viewDef := newTestViewDefinitionWithColumns("TestView", "Patient", "id")

		_, err := client.Flatten(viewDef, newTestResources("1", "2"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "(row 2)")
	})

	t.Run("empty body yields no rows", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		viewDef := newTestViewDefinitionWithColumns("TestView", "Patient", "id")

		rows, err := client.Flatten(viewDef, newTestResources("1"))
		require.NoError(t, err)
		assert.Empty(t, rows)
	})

	t.Run("renders JSON types as documented", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"decimal":1.50,"int":2,"bool":true,"null":null,"object":{"a":1.50},"array":["x",false]}` + "\n"))
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		viewDef := newTestViewDefinitionWithColumns("TestView", "Observation",
			"decimal", "int", "bool", "null", "object", "array")

		rows, err := client.Flatten(viewDef, newTestResources("1"))
		require.NoError(t, err)
		// A number keeps its source text (1.50 stays 1.50), a boolean becomes
		// true/false, null becomes an empty cell, and nested structures
		// become compact JSON.
		assert.Equal(t, [][]string{
			{"1.50", "2", "true", "", `{"a":1.50}`, `["x",false]`},
		}, rows)
	})

	t.Run("empty resources", func(t *testing.T) {
		client := services.NewFlattenerClient(newTestFlatteningConfig("http://localhost:8080"), noRetryConfig(), nil, lib.DefaultLogger)

		result, err := client.Flatten(models.ViewDefinition{Name: "TestView"}, []json.RawMessage{})
		require.NoError(t, err)
		assert.Empty(t, result)
	})

	t.Run("connection refused", func(t *testing.T) {
		config := models.FlatteningConfig{
			ServiceURL: "http://localhost:59999",
			Timeout:    1 * time.Second,
		}
		client := services.NewFlattenerClient(config, noRetryConfig(), nil, lib.DefaultLogger)

		_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), newTestResources("1"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "request failed")
	})
}

func TestFlattenerClient_WithCustomTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"1","name":"Test"}` + "\n"))
	}))
	defer server.Close()

	// Provide a non-nil transport to exercise the transport injection branch
	transport := &http.Transport{}
	client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), transport, lib.DefaultLogger)

	rows, err := client.Flatten(newTestViewDefinitionWithColumns("TestView", "Patient", "id", "name"), newTestResources("1"))
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"1", "Test"}}, rows)
}

func TestFlattenerClient_ConfiguredTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	config := models.FlatteningConfig{ServiceURL: server.URL, Timeout: 50 * time.Millisecond}
	client := services.NewFlattenerClient(config, noRetryConfig(), nil, lib.DefaultLogger)

	_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), newTestResources("1"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out after 50ms")
}

func TestFlattenerClient_Flatten_NoRetryOnTimeout(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer server.Close()

	config := models.FlatteningConfig{ServiceURL: server.URL, Timeout: 50 * time.Millisecond}
	client := services.NewFlattenerClient(config, fastRetryConfig(3), nil, lib.DefaultLogger)

	_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), newTestResources("1"))
	require.Error(t, err)
	assert.Equal(t, int32(1), attempts.Load(), "a timed-out flattener request must not be sent again")
	assert.Contains(t, err.Error(), "services.flattening.batch_size_mb")
	assert.Contains(t, err.Error(), "services.flattening.timeout")
}

func TestFlattenerClient_Flatten_TimeoutWhileReadingBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"1"}` + "\n"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer server.Close()

	config := models.FlatteningConfig{ServiceURL: server.URL, Timeout: 100 * time.Millisecond}
	client := services.NewFlattenerClient(config, fastRetryConfig(3), nil, lib.DefaultLogger)

	_, err := client.Flatten(newTestViewDefinitionWithColumns("TestView", "Patient", "id"), newTestResources("1", "2"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "services.flattening.batch_size_mb")
	assert.Contains(t, err.Error(), "services.flattening.timeout")
}

func TestFlattenerClient_HealthCheck(t *testing.T) {
	t.Run("healthy service", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/fhir/metadata", r.URL.Path)
			_, _ = w.Write([]byte(servicestest.FlattenerCapabilityStatement))
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		assert.NoError(t, client.HealthCheck())
	})

	t.Run("unhealthy service", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		err := client.HealthCheck()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 503")
	})

	t.Run("HTTP 400 is an error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		err := client.HealthCheck()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 400")
	})

	t.Run("HTTP 204 has no CapabilityStatement", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		err := client.HealthCheck()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is not a flattener")
	})

	t.Run("HTTP 404 is an error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()

		client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
		err := client.HealthCheck()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 404")
	})

	t.Run("connection refused", func(t *testing.T) {
		config := models.FlatteningConfig{
			ServiceURL: "http://localhost:59998",
			Timeout:    1 * time.Second,
		}
		client := services.NewFlattenerClient(config, noRetryConfig(), nil, lib.DefaultLogger)
		err := client.HealthCheck()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "flattener does not answer at http://localhost:59998/fhir/metadata")
	})
}

func metadataBodyClient(t *testing.T, body string, requests *atomic.Int32) *services.FlattenerClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/fhir+json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	retry := models.RetryConfig{MaxAttempts: 3, InitialBackoffMs: 1, MaxBackoffMs: 1}
	return services.NewFlattenerClient(newTestFlatteningConfig(server.URL), retry, nil, lib.DefaultLogger)
}

func TestFlattenerClient_HealthCheck_AcceptsFlattenerCapabilityStatement(t *testing.T) {
	var requests atomic.Int32
	client := metadataBodyClient(t, servicestest.FlattenerCapabilityStatement, &requests)

	assert.NoError(t, client.HealthCheck())
}

func TestFlattenerClient_HealthCheck_RejectsServiceThatIsNotAFlattener(t *testing.T) {
	tests := map[string]struct {
		body    string
		message string
	}{
		"statement without $run": {
			body:    `{"resourceType":"CapabilityStatement","rest":[{"mode":"server","resource":[{"type":"Patient"}],"operation":[{"name":"$export"},{"name":"$validate"}]}]}`,
			message: "its CapabilityStatement declares no $run operation",
		},
		"$run only at system level": {
			body:    `{"resourceType":"CapabilityStatement","rest":[{"mode":"server","operation":[{"name":"$run"}]}]}`,
			message: "its CapabilityStatement declares no $run operation for ViewDefinition",
		},
		"$run on another resource type": {
			body:    `{"resourceType":"CapabilityStatement","rest":[{"mode":"server","resource":[{"type":"Patient","operation":[{"name":"$run"}]}]}]}`,
			message: "its CapabilityStatement declares no $run operation for ViewDefinition",
		},
		"statement without rest": {
			body:    `{"resourceType":"CapabilityStatement"}`,
			message: "its CapabilityStatement declares no $run operation",
		},
		"other resource type": {
			body:    `{"resourceType":"OperationOutcome"}`,
			message: "/fhir/metadata returned no CapabilityStatement",
		},
		"not JSON": {
			body:    "<html>",
			message: "/fhir/metadata returned no CapabilityStatement",
		},
		"empty body": {
			body:    "",
			message: "/fhir/metadata returned no CapabilityStatement",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			client := metadataBodyClient(t, tt.body, &requests)

			err := client.HealthCheck()

			require.Error(t, err)
			assert.Contains(t, err.Error(), "is not a flattener")
			assert.Contains(t, err.Error(), tt.message)
			assert.Equal(t, int32(1), requests.Load())
		})
	}
}

func TestFlattenerServiceError_Error(t *testing.T) {
	t.Run("basic error message", func(t *testing.T) {
		err := &services.ServiceError{
			Service:    "Flattener",
			StatusCode: 400,
			Status:     "Bad Request",
		}
		msg := err.Error()
		assert.Contains(t, msg, "HTTP 400")
		assert.Contains(t, msg, "Bad Request")
	})

	t.Run("error with body", func(t *testing.T) {
		err := &services.ServiceError{
			Service:    "Flattener",
			StatusCode: 400,
			Status:     "Bad Request",
			Body:       `{"error": "Invalid ViewDefinition"}`,
		}
		msg := err.Error()
		assert.Contains(t, msg, "Invalid ViewDefinition")
	})

	t.Run("400 error includes helpful context", func(t *testing.T) {
		err := &services.ServiceError{
			Service:    "Flattener",
			StatusCode: 400,
			Status:     "Bad Request",
		}
		msg := err.Error()
		assert.Contains(t, msg, "Possible causes")
		assert.Contains(t, msg, "Invalid ViewDefinition")
	})

	t.Run("500 error includes helpful context", func(t *testing.T) {
		err := &services.ServiceError{
			Service:    "Flattener",
			StatusCode: 500,
			Status:     "Internal Server Error",
		}
		msg := err.Error()
		assert.Contains(t, msg, "Possible causes")
	})
}

func TestFlattenerClient_InvalidURL(t *testing.T) {
	invalidConfig := models.FlatteningConfig{
		ServiceURL: "://invalid-url",
		Timeout:    1 * time.Second,
	}
	client := services.NewFlattenerClient(invalidConfig, noRetryConfig(), nil, lib.DefaultLogger)

	t.Run("flatten request", func(t *testing.T) {
		_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), newTestResources("1"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to create request")
	})

	t.Run("health check", func(t *testing.T) {
		err := client.HealthCheck()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to create health check request")
	})
}

func TestFlattenerClient_HTTPErrors(t *testing.T) {
	tests := []struct {
		name        string
		statusCode  int
		isRetryable bool
	}{
		{"400 Bad Request", http.StatusBadRequest, false},
		{"404 Not Found", http.StatusNotFound, false},
		{"500 Internal Server Error", http.StatusInternalServerError, true},
		{"503 Service Unavailable", http.StatusServiceUnavailable, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte(`{"error": "test error"}`))
			}))
			defer server.Close()

			client := services.NewFlattenerClient(newTestFlatteningConfig(server.URL), noRetryConfig(), nil, lib.DefaultLogger)
			_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), newTestResources("1"))

			require.Error(t, err)
			var flattenerErr *services.ServiceError
			require.True(t, errors.As(err, &flattenerErr), "expected *ServiceError in chain")
			assert.Equal(t, tt.statusCode, flattenerErr.StatusCode)
			assert.Equal(t, tt.isRetryable, flattenerErr.IsRetryable())
		})
	}
}

func TestFlattenerClient_Flatten_RetriesOnEOF(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		if attempt <= 2 {
			// Simulate EOF by closing connection without writing a response.
			// httptest.Server exposes the hijacker interface on the ResponseWriter.
			hj, ok := w.(http.Hijacker)
			require.True(t, ok, "httptest server must support Hijack")
			conn, _, err := hj.Hijack()
			require.NoError(t, err)
			_ = conn.Close()
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"1","name":"Alice"}` + "\n"))
	}))
	defer server.Close()

	client := services.NewFlattenerClient(
		newTestFlatteningConfig(server.URL),
		fastRetryConfig(3),
		nil, lib.DefaultLogger,
	)

	rows, err := client.Flatten(newTestViewDefinitionWithColumns("TestView", "Patient", "id", "name"), newTestResources("1"))
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"1", "Alice"}}, rows)
	assert.Equal(t, int32(3), attempts.Load(), "expected 3 attempts (2 EOF + 1 success)")
}

func TestFlattenerClient_Flatten_RetriesOnTransientHTTP(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		if attempt == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("temporarily unavailable"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"1","name":"Bob"}` + "\n"))
	}))
	defer server.Close()

	client := services.NewFlattenerClient(
		newTestFlatteningConfig(server.URL),
		fastRetryConfig(3),
		nil, lib.DefaultLogger,
	)

	rows, err := client.Flatten(newTestViewDefinitionWithColumns("TestView", "Patient", "id", "name"), newTestResources("1"))
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"1", "Bob"}}, rows)
	assert.Equal(t, int32(2), attempts.Load())
}

func TestFlattenerClient_Flatten_NoRetryOnNonTransient(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad request"))
	}))
	defer server.Close()

	client := services.NewFlattenerClient(
		newTestFlatteningConfig(server.URL),
		fastRetryConfig(3),
		nil, lib.DefaultLogger,
	)

	_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), newTestResources("1"))
	require.Error(t, err)
	assert.Equal(t, int32(1), attempts.Load(), "should not retry non-transient errors")

	var flattenerErr *services.ServiceError
	require.True(t, errors.As(err, &flattenerErr))
	assert.Equal(t, http.StatusBadRequest, flattenerErr.StatusCode)
}

func TestFlattenerClient_Flatten_ExhaustsRetries(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		// Always close connection to simulate persistent EOF
		hj, ok := w.(http.Hijacker)
		require.True(t, ok)
		conn, _, err := hj.Hijack()
		require.NoError(t, err)
		_ = conn.Close()
	}))
	defer server.Close()

	client := services.NewFlattenerClient(
		newTestFlatteningConfig(server.URL),
		fastRetryConfig(3),
		nil, lib.DefaultLogger,
	)

	_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), newTestResources("1"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "3 attempts")
	assert.Equal(t, int32(3), attempts.Load())
}

func TestFlattenerClient_Flatten_MaxAttemptsOverridesGlobalRetry(t *testing.T) {
	tests := map[string]struct {
		maxAttempts int
		expected    int32
	}{
		"flattener value one":     {maxAttempts: 1, expected: 1},
		"flattener value set":     {maxAttempts: 2, expected: 2},
		"flattener value not set": {maxAttempts: 0, expected: 4},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer server.Close()

			config := newTestFlatteningConfig(server.URL)
			config.MaxAttempts = tc.maxAttempts
			client := services.NewFlattenerClient(config, fastRetryConfig(4), nil, lib.DefaultLogger)

			_, err := client.Flatten(newTestViewDefinition("TestView", "Patient"), newTestResources("1"))
			require.Error(t, err)
			assert.Equal(t, tc.expected, attempts.Load())
		})
	}
}

func TestFlattenerClient_HealthCheck_RetriesOnEOF(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		if attempt == 1 {
			hj, ok := w.(http.Hijacker)
			require.True(t, ok)
			conn, _, err := hj.Hijack()
			require.NoError(t, err)
			_ = conn.Close()
			return
		}
		_, _ = w.Write([]byte(servicestest.FlattenerCapabilityStatement))
	}))
	defer server.Close()

	client := services.NewFlattenerClient(
		newTestFlatteningConfig(server.URL),
		fastRetryConfig(3),
		nil, lib.DefaultLogger,
	)

	err := client.HealthCheck()
	require.NoError(t, err)
	assert.Equal(t, int32(2), attempts.Load())
}

func TestFlattenerClient_HealthCheck_RetriesOnTransientHTTP(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := attempts.Add(1)
		if attempt == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(servicestest.FlattenerCapabilityStatement))
	}))
	defer server.Close()

	client := services.NewFlattenerClient(
		newTestFlatteningConfig(server.URL),
		fastRetryConfig(3),
		nil, lib.DefaultLogger,
	)

	err := client.HealthCheck()
	require.NoError(t, err)
	assert.Equal(t, int32(2), attempts.Load())
}

// TestFlattenerClient_ReadResponseBodyError exercises the response-body read
// failure branch: the server promises more bytes than it sends, then closes the
// connection mid-object, so the streaming NDJSON decode fails.
func TestFlattenerClient_ReadResponseBodyError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("expected an http.Hijacker")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\nContent-Type: application/x-ndjson\r\n\r\n{\"id\":\"1")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	defer server.Close()

	client := services.NewFlattenerClient(
		models.FlatteningConfig{ServiceURL: server.URL, Timeout: 5 * time.Second},
		models.RetryConfig{MaxAttempts: 1, InitialBackoffMs: 1, MaxBackoffMs: 1},
		nil,
		lib.NewLogger(lib.LogLevelError),
	)

	_, err := client.Flatten(
		models.ViewDefinition{Name: "V", Resource: "Patient"},
		[]json.RawMessage{json.RawMessage(`{"resourceType":"Patient"}`)},
	)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse NDJSON from flattener")
}

// A resource that encoding/json cannot marshal must fail the request before
// the client opens a connection, so the caller sees a marshal error rather
// than a transport error.
func TestFlattenerClient_Flatten_UnmarshalableResource(t *testing.T) {
	client := services.NewFlattenerClient(
		newTestFlatteningConfig("http://flattener.invalid"),
		noRetryConfig(),
		nil,
		lib.NewLogger(lib.LogLevelError),
	)

	// Truncated JSON is not a valid raw message.
	resources := []json.RawMessage{json.RawMessage(`{"resourceType":`)}

	rows, err := client.Flatten(newTestViewDefinition("patients", "Patient"), resources)

	require.Error(t, err)
	assert.Nil(t, rows)
	assert.Contains(t, err.Error(), "failed to marshal request")
}
