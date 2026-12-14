# Testing

Testing guidelines and strategies for Aether development.

Aether follows Test-Driven Development (TDD) principles with comprehensive unit, integration, and contract testing.

## Testing Philosophy

- **Tests First**: Write tests before implementation (Red → Green → Refactor)
- **Comprehensive Coverage**: Unit, integration, and contract tests work together
- **Isolated Tests**: Unit tests run without external services
- **Integration Tests**: Real services (TORCH, DIMP) via Docker Compose
- **Contract Tests**: Verify HTTP API specifications match implementation

## Testing Framework

Aether uses:
- **Testing library**: Go's standard `testing` package
- **Assertions**: `testify/assert` for fluent assertions
- **Mocking**: Interface-based mocking for external services
- **Integration tests**: Docker Compose for service dependencies

## Test Organization

```
internal/<package>/       # Unit tests sit beside their package
tests/
├── integration/          # Integration tests (with services)
│   ├── torch_integration_test.go
│   └── dimp_integration_test.go
└── contract/             # HTTP service contracts
    ├── torch_api_contract_test.go
    └── dimp_api_contract_test.go
```

## Unit Testing

Unit tests validate pure functions in isolation without external dependencies.

### Running Unit Tests

```bash
# Run all unit tests
make test-unit

# Run specific test suite
go test -v ./internal/... ./cmd/...

# Run specific test
go test -v ./internal/... -run TestImportStep
```

### Unit Test Example

```go
func TestImportStep(t *testing.T) {
    // Arrange
    config := &models.Config{...}
    job := &models.PipelineJob{...}

    // Act
    result, err := ImportStep(context.Background(), job, config)

    // Assert
    assert.NoError(t, err)
    assert.NotNil(t, result)
    assert.Equal(t, 100, result.EntryCount)
}
```

### Unit Test Best Practices

- **Name tests clearly**: `TestFunctionName` or `TestFunctionName_Scenario`
- **Use table-driven tests** for multiple scenarios:

```go
testCases := []struct {
    name    string
    input   string
    want    int
    wantErr bool
}{
    {"valid", "data.ndjson", 100, false},
    {"invalid", "invalid.txt", 0, true},
}

for _, tc := range testCases {
    t.Run(tc.name, func(t *testing.T) {
        got, err := Process(tc.input)
        assert.Equal(t, tc.want, got)
        assert.Equal(t, tc.wantErr, err != nil)
    })
}
```

- **Mock external dependencies**:

```go
// Define interface-based mock
type mockTORCHClient struct{}

func (m *mockTORCHClient) Extract(ctx context.Context, crtdlPath string) (io.Reader, error) {
    return strings.NewReader("sample data"), nil
}

// Use mock in test
func TestExtractWithMock(t *testing.T) {
    client := &mockTORCHClient{}
    // ... test with mock
}
```

## Integration Testing

Integration tests validate the entire pipeline with real services.

### Prerequisites

- Docker & Docker Compose installed
- Services configured in `.github/test/docker-compose.yml`

### Running Integration Tests

```bash
# Start test environment
cd .github/test
make start

# In another terminal, run tests
cd ../..
make test-integration

# Stop services
cd .github/test
make stop
```

### Service-Specific Integration Tests

```bash
# Test TORCH integration only
cd .github/test
make torch-up
make torch-test
make torch-down

# Test DIMP integration only
cd .github/test
make dimp-up
make dimp-test
make dimp-down
```

### Integration Test Example

```go
func TestTORCHIntegration(t *testing.T) {
    if testing.Short() {
        t.Skip("Skipping integration test")
    }

    // Create real client (connects to Docker service)
    client := services.NewTORCHClient("http://localhost:8080")

    // Test with real CRTDL query
    result, err := client.Extract(context.Background(), "queries/test.json")
    assert.NoError(t, err)
    assert.NotNil(t, result)
}
```

## Contract Testing

Contract tests verify HTTP API specifications between services.

### Running Contract Tests

```bash
# Start services first
cd .github/test && make start

# Run contract tests
cd ../..
make test-contract

# Stop services
cd .github/test && make stop
```

### Example Contract Test

```go
func TestTORCHAPIContract(t *testing.T) {
    // Verify TORCH API returns expected response format
    resp, err := http.Get("http://localhost:8080/fhir/result/test")
    assert.NoError(t, err)
    assert.Equal(t, http.StatusOK, resp.StatusCode)

    // Verify response contains expected fields
    var data map[string]interface{}
    json.NewDecoder(resp.Body).Decode(&data)
    assert.Contains(t, data, "status")
    assert.Contains(t, data, "results")
}
```

## Running All Tests

### Quick Local Tests (Unit Only)

```bash
make test      # or: go test ./...
```

### Full Test Suite (Unit + Integration + Contract)

```bash
make test-with-services
```

### Check Coverage

```bash
make coverage
```

Generates coverage report in `coverage/` directory.

## Test Organization & TDD Workflow

### TDD Cycle

1. **Write failing test** (RED):
   ```bash
   vim internal/<package>/feature_test.go
   go test -v ./internal/... -run TestNewFeature
   ```

2. **Implement minimum code** (GREEN):
   ```bash
   vim internal/pipeline/feature.go
   go test -v ./internal/... -run TestNewFeature
   ```

3. **Refactor** (REFACTOR):
   ```bash
   # Improve code quality while keeping tests green
   go test ./...
   ```

### Example: Adding a New Step

```bash
# 1. Write tests first
vim internal/pipeline/validation_test.go
# Add TestValidationStep, TestValidationStep_InvalidData, etc.

# 2. Run tests (should fail - RED)
go test -v ./internal/... -run TestValidation

# 3. Implement the step
vim internal/pipeline/validation.go
# Implement ValidateStep function

# 4. Run tests (should pass - GREEN)
go test -v ./internal/... -run TestValidation

# 5. Refactor and ensure all tests pass
make test
```

## Debugging Tests

### Verbose Test Output

```bash
go test -v ./...
```

### Run Specific Test with Debugging

```bash
go test -v ./internal/... -run TestImportStep
```

### Profile Test Performance

```bash
go test -cpuprofile=cpu.prof -memprofile=mem.prof ./...
go tool pprof cpu.prof
```

### Check for Race Conditions

```bash
go test -race ./...
```

## Troubleshooting Test Failures

### "connection refused" Errors

Ensure test services are running:
```bash
cd .github/test
make start
```

### Import Tests Fail

Check that jobs directory exists and has write permissions:
```bash
mkdir -p ./jobs
chmod 755 ./jobs
```

### TORCH Tests Fail

Verify TORCH service is running and sample data exists:
```bash
docker ps | grep torch
ls .github/test/torch/queries/
```

## Mutation Testing

`make mutation` and `make mutation-diff` use gremlins. See "Mutation testing" in `AGENTS.md` for the commands.

gremlins runs in integration mode for every package. In this mode, gremlins also uses the tests that are not in the package under test. The tests in `tests/integration` kill many mutants of the packages in `internal/`. Without integration mode, these kills are lost.

The table shows the killed mutants of each package, measured with gremlins v0.6.0 on a machine with four cores and no other load. "Lost" is the number of mutants that the run with integration mode kills and the run without it does not kill.

| Package | Killed without | Killed with | Lost | Time without | Time with |
|---|---|---|---|---|---|
| `internal/preflight` | 1 | 23 | 22 | 4 s | 178 s |
| `internal/send` | 33 | 132 | 99 | 27 s | 682 s |
| `internal/ui` | 68 | 68 | 0 | 85 s | 194 s |
| `internal/lib` | 172 | 189 | 18 | 240 s | 1533 s |
| `internal/models` | 242 | 338 | 96 | 102 s | 4198 s |
| `internal/services` | 338 | 689 | 352 | 1543 s | 7538 s |
| `internal/pipeline` | 106 | 361 | 256 | 195 s | 5155 s |

Only `internal/ui` loses no kill. The saving for this one package is about 110 s. `make mutation-diff` runs all changed packages in one gremlins run, and one run has one mode. A mode for each package needs one gremlins run for each package. This is more tooling for a small gain, so the mode stays on for all packages.

Each part of the tooling has a reason:

- `integration: true` in `.gremlins.yaml`: without it, the runs lose 96 of 338 kills in `internal/models` and 352 of 689 kills in `internal/services`.
- `scripts/mutationgo`: integration mode runs the complete test suite for each mutant. This takes many hours. The wrapper runs only the tests that cover the mutated line.
- `coverpkg: ./internal/...`: a test outside a package gives coverage of this package only with this setting.
- `workers: 2` and `timeout-coefficient: 6`: with other values, the number of TIMED OUT mutants changes between runs.

Two traps apply when you change this tooling:

- `threshold.efficacy` does not count mutants that are NOT COVERED. A run can pass the threshold and lose many kills. Compare the sets of killed mutants, not only the efficacy.
- A test that fails when it runs alone stops the test selection of the wrapper, and every mutant runs the complete suite. Some tests need a normal user (for example, tests that make a directory read-only). They fail as root. Run the measurement as a normal user.

## Next Steps

- [Architecture](./architecture.md) - Understand system design
- [Contributing](./contributing.md) - How to contribute changes
- [Coding Guidelines](./coding-guidelines.md) - Code style and standards
