package services

import (
	"fmt"
	"io"
	"net/http"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
)

// ServiceName labels the service of a classified error.
type ServiceName string

const (
	ServiceDIMP       ServiceName = "DIMP"
	ServiceValidation ServiceName = "validation"
	ServiceFlattener  ServiceName = "Flattener"
	ServiceDownload   ServiceName = "download"
)

// ServiceError is the single classified error for FHIR-JSON service calls
// (DIMP, validation, flattener). It carries the originating service so its
// message can surface service-specific operator guidance.
type ServiceError struct {
	Service    ServiceName
	StatusCode int
	Status     string
	ErrorType  models.ErrorType
	Body       string
}

func (e *ServiceError) Error() string {
	msg := fmt.Sprintf("%s service error: HTTP %d: %s", e.Service, e.StatusCode, e.Status)
	if e.Body != "" {
		msg += fmt.Sprintf("\nResponse: %s", e.Body)
	}
	msg += serviceHint(e.Service, e.StatusCode)
	return msg
}

// IsRetryable reports whether this error should be retried.
func (e *ServiceError) IsRetryable() bool {
	return e.ErrorType == models.ErrorTypeTransient
}

// serviceHint returns operator guidance for known service/status combinations.
func serviceHint(service ServiceName, statusCode int) string {
	switch service {
	case ServiceDIMP:
		if statusCode == 500 {
			return "\n\nPossible causes:" +
				"\n  - VFPS pseudonymization namespace not initialized" +
				"\n  - Invalid FHIR resource structure" +
				"\n  - DIMP service configuration issue" +
				"\n\nFor VFPS namespace errors, ensure the required namespace(s) are created via the VFPS API:" +
				"\n  curl -X POST http://vfps:8080/api/v1/Namespace -H 'content-type: application/json' -d '{\"name\":\"patient-identifiers\",...}'"
		}
	case ServiceFlattener:
		switch statusCode {
		case 400:
			return "\n\nPossible causes:" +
				"\n  - Invalid ViewDefinition structure" +
				"\n  - Malformed FHIR resources" +
				"\n  - Missing required fields in request"
		case 500:
			return "\n\nPossible causes:" +
				"\n  - ViewDefinition processing error" +
				"\n  - fhir-flattener service configuration issue"
		}
	}
	return ""
}

// maxErrorBodyBytes limits how much of an error response body is kept, because
// a server that aether does not control can send an error body of any size.
const maxErrorBodyBytes = 64 << 10

// classifyHTTPResponse reads an error response body and builds the single
// classified ServiceError. This is the one HTTP-status error-classification
// block shared by every FHIR-JSON client.
func classifyHTTPResponse(service ServiceName, resp *http.Response) *ServiceError {
	return &ServiceError{
		Service:    service,
		StatusCode: resp.StatusCode,
		Status:     resp.Status,
		ErrorType:  lib.ClassifyHTTPError(resp.StatusCode),
		Body:       readErrorBody(resp.Body),
	}
}

// readErrorBody reads one byte more than maxErrorBodyBytes to know if the
// body is longer than the limit.
func readErrorBody(body io.Reader) string {
	bodyBytes, _ := io.ReadAll(io.LimitReader(body, maxErrorBodyBytes+1))
	if len(bodyBytes) <= maxErrorBodyBytes {
		return string(bodyBytes)
	}
	return fmt.Sprintf("%s\n[truncated after %d bytes]", bodyBytes[:maxErrorBodyBytes], maxErrorBodyBytes)
}
