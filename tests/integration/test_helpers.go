package integration

import (
	"crypto/md5"
	"fmt"

	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

// CreateLargeTestBundle generates a 50MB Bundle with 100k entries for stress testing
// Each Condition resource is ~500 bytes, resulting in approximately 50MB total
func CreateLargeTestBundle() map[string]any {
	return testhelpers.CreateTestBundle(100000, 1) // ~1KB per entry = ~100MB, adjust down for 50MB
}

// MockPseudonymizeEntry simulates DIMP pseudonymization by deterministically modifying resource data
// This creates a consistent pseudonymized version for testing without actual DIMP service
func MockPseudonymizeEntry(entry map[string]any) map[string]any {
	// Create a copy to avoid mutating input
	pseudonymized := make(map[string]any)
	for k, v := range entry {
		pseudonymized[k] = v
	}

	// Extract resource from entry
	if resource, ok := pseudonymized["resource"].(map[string]any); ok {
		pseudoResource := make(map[string]any)
		for k, v := range resource {
			pseudoResource[k] = v
		}

		// Pseudonymize ID fields
		if id, ok := pseudoResource["id"].(string); ok {
			pseudoResource["id"] = "pseudo-" + hashValue(id)
		}

		// Pseudonymize subject reference if present
		if subject, ok := pseudoResource["subject"].(map[string]any); ok {
			if ref, ok := subject["reference"].(string); ok {
				pseudoSubject := make(map[string]any)
				pseudoSubject["reference"] = hashValue(ref)
				pseudoResource["subject"] = pseudoSubject
			}
		}

		pseudonymized["resource"] = pseudoResource
	}

	// Update fullUrl with pseudonymized ID
	if resource, ok := pseudonymized["resource"].(map[string]any); ok {
		if id, ok := resource["id"].(string); ok {
			pseudonymized["fullUrl"] = "urn:uuid:" + id
		}
	}

	return pseudonymized
}

// hashValue creates a deterministic hash of a value for pseudonymization
func hashValue(value string) string {
	hash := md5.Sum([]byte(value))
	return fmt.Sprintf("%x", hash)[:16] // Return first 16 chars of hex digest
}
