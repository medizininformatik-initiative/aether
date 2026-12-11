#!/usr/bin/env bash
set -euo pipefail

# E2E test for 'aether pipeline start --cohort-file' against a real TORCH server.
# Run it from .github/test after run-e2e-test.sh: it uses the aether binary in
# the aether-runner container and the test data of upload-testdata.sh.
#
# The CRTDL selects male patients. The test data has one male patient. The
# fixture adds two female patients, and the cohort file names only these two.
# Thus the test passes only if TORCH extracts the patients of the cohort file
# and does not select the cohort from the CRTDL.
#
# 1. Upload the fixture to the FHIR server of TORCH.
# 2. Start a pipeline with the cohort file and wait for completion.
# 3. Make sure that the import step has exactly the patients of the cohort file.
# 4. Make sure that the output, state.json and job.log contain no patient ID.

RUNNER=(docker compose exec -T aether-runner)
FIXTURE=torch/cohort-testdata/cohort-patients.json
COHORT_IDS=(aether-cohort-e2e-pat-1 aether-cohort-e2e-pat-2)
OUTPUT_FILE="$(mktemp -t aether-cohort-XXXXXX.log)"
trap 'rm -f "$OUTPUT_FILE"' EXIT

fail() {
    echo "❌ $*" >&2
    echo "--- pipeline start output ---" >&2
    cat "$OUTPUT_FILE" >&2 || true
    exit 1
}

echo "Copying aether binary into container..."
docker compose cp ../../bin/aether aether-runner:/app/aether
"${RUNNER[@]}" chmod +x /app/aether

echo "➡️ Uploading the cohort fixture to torch-hds..."
hds_base_url="http://$(docker compose port torch-hds 8080)/fhir"
curl --silent --show-error --fail --output /dev/null \
    --header "Content-Type: application/fhir+json" \
    --data @"$FIXTURE" "$hds_base_url" || fail "Upload of the fixture failed"

# One ID as it is and one with the prefix Patient/, the two forms of the cohort file.
printf '%s\nPatient/%s\n' "${COHORT_IDS[0]}" "${COHORT_IDS[1]}" |
    "${RUNNER[@]}" sh -c 'cat > /app/cohort.txt'

echo "➡️ Starting pipeline with the cohort file..."
"${RUNNER[@]}" /app/aether pipeline start aether-cohort.yaml torch/queries/example-crtdl.json \
    --cohort-file /app/cohort.txt >"$OUTPUT_FILE" 2>&1 || fail "pipeline start failed"
cat "$OUTPUT_FILE"

JOB_ID=$(grep -oP 'Created pipeline job: \K[a-f0-9_-]+' "$OUTPUT_FILE" || true)
[[ -n "$JOB_ID" ]] || fail "No job ID in the pipeline output"
JOB_DIR="/app/jobs/$JOB_ID"

STATE=$("${RUNNER[@]}" cat "$JOB_DIR/state.json")
JOB_LOG=$("${RUNNER[@]}" cat "$JOB_DIR/job.log")

JOB_STATUS=$(jq -r '.status' <<<"$STATE")
[[ "$JOB_STATUS" == "completed" ]] || fail "Job status is '$JOB_STATUS', expected 'completed'"
echo "✅ Job status: completed"

COHORT_PATH=$(jq -r '.cohort_path // empty' <<<"$STATE")
[[ "$COHORT_PATH" == */"$JOB_ID"/cohort.txt ]] \
    || fail "cohort_path is '$COHORT_PATH', expected the cohort.txt of job $JOB_ID"
COHORT_MODE=$("${RUNNER[@]}" stat -c '%a' "$JOB_DIR/cohort.txt")
[[ "$COHORT_MODE" == "600" ]] || fail "cohort.txt has mode $COHORT_MODE, expected 600"
echo "✅ state.json records the copy of the cohort file, and the copy has mode 600"

EXTRACTED=$("${RUNNER[@]}" sh -c "cat $JOB_DIR/import/*.ndjson" |
    jq -r '.. | objects | select(.resourceType? == "Patient") | .id' | sort -u)
EXPECTED=$(printf '%s\n' "${COHORT_IDS[@]}" | sort -u)
[[ "$EXTRACTED" == "$EXPECTED" ]] || fail "TORCH extracted the patients
$EXTRACTED
expected exactly
$EXPECTED"
echo "✅ TORCH extracted exactly the patients of the cohort file"

for id in "${COHORT_IDS[@]}"; do
    ! grep -qF "$id" "$OUTPUT_FILE" || fail "The output of pipeline start contains a patient ID"
    ! grep -qF "$id" <<<"$STATE" || fail "state.json contains a patient ID"
    ! grep -qF "$id" <<<"$JOB_LOG" || fail "job.log contains a patient ID"
done
echo "✅ The output, state.json and job.log contain no patient ID"

echo "🎉 Cohort E2E test passed"
