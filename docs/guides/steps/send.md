# Send

Uploads pipeline output to a destination. Supports three modes selected via `send_as`:

- `direct_resource_load` — POST FHIR resources to a FHIR server using transaction bundles
- `transfer_load` — wrap files in `Binary` / `DocumentReference` resources and PUT them to a DSF transfer server
- `s3_upload` — upload files directly to an S3-compatible object store (AWS S3, MinIO, Ceph)

## Direct Resource Load

Sends NDJSON directly to a FHIR server using transaction bundles.

```yaml
services:
  send:
    send_as: "direct_resource_load"
    url: "https://fhir-server.example.com"  # server root; /fhir appended by client
    batch_size: 100  # resources per transaction (0-1000, default 100)
    auth:
      username: "${FHIR_USER}"
      password: "${FHIR_PASSWORD}"

pipeline:
  enabled_steps:
    - local_import
    - dimp
    - send
```

### How it Works

1. Reads NDJSON files from input directory
2. Batches resources into transaction bundles
3. Uploads each bundle to the FHIR server
4. Uses PUT for resources with IDs, POST for resources without

## Transfer Load

Packages files for DSF-based transfer using Binary/DocumentReference resources.

```yaml
services:
  send:
    send_as: "transfer_load"
    url: "https://transfer-server.example.com"  # server root; /fhir appended by client
    auth:
      oauth_issuer_uri: "${OAUTH_ISSUER}"
      oauth_client_id: "${OAUTH_CLIENT_ID}"
      oauth_client_secret: "${OAUTH_CLIENT_SECRET}"
    transfer:
      project_identifier: "MII-PROJECT"
      organization_identifier: "your-org.example.de"

pipeline:
  enabled_steps:
    - local_import
    - dimp
    - send
```

### How it Works

1. Reads all files from input directory
2. Zips each file and wraps in FHIR Binary resource. The name of the zip entry is the path of the file relative to the input directory, with forward slashes.
3. Uploads the Binary resources one file at a time. The ID of each Binary is made from the job ID and the name of the file, so it is the same in every run of the job. The job directory lists the uploaded files in `transfer_manifest.json`.
4. Makes one DocumentReference that links each Binary resource one time. The ID of the DocumentReference is made from the job ID.
5. Uploads the DocumentReference.

Before the first upload, the send opens each file. If a file cannot be opened, the send stops and uploads nothing. A read error later in a file stops the send after the earlier files are on the server. Resume the job to send the remaining files.

If an upload fails, resume the job, for example with `aether pipeline continue`. The resumed run uploads only the files that are not in `transfer_manifest.json`. Then it uploads the DocumentReference. The manifest records the SHA-256 hash of each uploaded file. If the content of a file changed, the resumed run uploads that file again. If the server URL, the project identifier, or the job ID changed, the resumed run ignores the manifest and uploads all files. If the manifest is lost, the run uploads all files again. The IDs stay the same, thus the server overwrites the Binary resources and keeps no duplicate. A send after a complete send uploads all files again with the same IDs.

Before a resumed run skips a file, it searches the server for the Binary of the file, with `Binary?_id=...&_summary=true` and at most 50 IDs in one request. If the Binary is not on the server, for example because the server deleted it, the run uploads the file again. If the search fails, or its response is larger than 1 MiB, the run logs a warning and uploads all files again. A response can be that large if the server ignores `_summary`.

aether makes sure that the server accepted each Binary and the DocumentReference. aether does not make sure that the server keeps them unchanged after the send.

## S3 Upload

Uploads pipeline output files directly to an S3-compatible bucket. Works with AWS S3, MinIO, Ceph, and any other S3-API-compatible store.

```yaml
services:
  send:
    send_as: "s3_upload"
    s3:
      bucket: "${S3_BUCKET}"
      region: "eu-central-1"
      access_key_id: "${AWS_ACCESS_KEY_ID}"
      secret_access_key: "${AWS_SECRET_ACCESS_KEY}"

      # Optional: custom endpoint for non-AWS stores (MinIO, Ceph)
      # endpoint: "http://minio.example.com:9000"

      # Optional: required for MinIO and most non-AWS stores
      # use_path_style: true

      # Optional: per-upload timeout (default PT30M)
      # timeout: PT30M

pipeline:
  enabled_steps:
    - local_import
    - dimp
    - send
```

`url` is **not** required in `s3_upload` mode — it is only used by the FHIR send modes.

### How it Works

1. Reads all files from input directory (recursively)
2. Uploads each file to the configured bucket using AWS SDK v2
3. Records each uploaded file with its SHA-256 hash in `upload_manifest.json` in the job directory

If an upload fails, resume the job, for example with `aether pipeline continue`. The resumed run skips a file only if the manifest has a record for it with the same SHA-256 hash as the file. If the content of a file changed, the run uploads that file again. If the bucket, the endpoint, the region, or the job ID changed, the run ignores the manifest and uploads all files. If the manifest is lost or cannot be read, the run uploads all files again. This is also true for a manifest that an older aether version wrote. The objects keep the same keys, thus the bucket keeps no duplicate. A send after a complete send uploads all files again. aether does not check that an object is still in the bucket.

### Authentication

`access_key_id` and `secret_access_key` authenticate to the S3 API itself.

The optional top-level `auth` block is reused as **proxy authentication** for environments where the S3 endpoint sits behind an HTTP proxy that requires its own credentials. When `auth.username` and `auth.password` are set in `s3_upload` mode, Aether attaches a `Proxy-Authorization: Basic …` header to every S3 request without disturbing the AWS SDK's own `Authorization` signing header.

```yaml
services:
  send:
    send_as: "s3_upload"
    auth:                              # only used as proxy auth in s3_upload mode
      username: "${PROXY_USER}"
      password: "${PROXY_PASS}"
    s3:
      bucket: "${S3_BUCKET}"
      region: "eu-central-1"
      access_key_id: "${AWS_ACCESS_KEY_ID}"
      secret_access_key: "${AWS_SECRET_ACCESS_KEY}"
```

### Transient Errors

The S3 client classifies AWS responses such as `SlowDown`, `ServiceUnavailable`, `InternalError`, `RequestTimeout`, `TooManyRequests`, and connection-level failures (`connection reset`, `connection refused`, generic timeouts) as transient. These are retried according to the top-level `retry` settings; all other errors fail the step immediately.

## Start Check

Before the first step starts, `aether pipeline start` checks the send target with a 5-second timeout. The request changes nothing on the target. The start stops if the target is unreachable, rejects the credentials (HTTP 401 or 403), or sends another status than 2xx. The check runs only when the send step is not completed.

- `direct_resource_load` and `transfer_load`: `GET {url}/fhir/metadata` with the send credentials.
- `s3_upload`: `HeadBucket` for `s3.bucket`, with the S3 access key.


## Failed Requests

When the server refuses a request, the error message shows the server answer, but not the data
that caused it. Set `dump_failed_requests: true` to keep that data:

```yaml
services:
  send:
    dump_failed_requests: true
```

The step then writes two files to `jobs/<job-id>/send/failed/` for the request that failed:

| File | Content |
|------|---------|
| `<name>.request.json` | The body sent to the server, unchanged. Send it again after you correct it. |
| `<name>.response.txt` | The HTTP status and the body of the answer, usually an `OperationOutcome`. |

The name identifies the request:

- `direct_resource_load` — `<file>-batch-<n>`, the transaction Bundle for batch `n` of that file.
- `transfer_load` — `binary-<id>` or `documentreference-<id>`.

A `Binary` is written without its `data` element. That element only holds a copy of the input
file, which stays in the input directory of the step.

The step stops at the first request that fails, so one run writes one pair of files.

`s3_upload` mode writes no dump. That mode sends no FHIR resources, and the file that the
upload refused stays in the input directory of the step.

::: warning
The files hold pseudonymized patient data. Delete them when the analysis is complete, and
include them in the retention rules for the job directory.
:::

## Configuration Options

### Common

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `send_as` | string | — | `direct_resource_load`, `transfer_load`, or `s3_upload` (required) |
| `url` | string | — | FHIR server root URL. Required for `direct_resource_load` and `transfer_load`. Do not include `/fhir` — the client appends it. Ignored for `s3_upload`. |
| `batch_size` | int | 100 | Resources per transaction (`direct_resource_load` only, 0-1000) |
| `dump_failed_requests` | bool | false | Write the body of a rejected request to disk (`direct_resource_load` and `transfer_load` only, see [Failed Requests](#failed-requests)) |
| `auth` | object | — | Authentication (see below) |

### `transfer` (transfer_load only)

| Option | Description |
|--------|-------------|
| `transfer.project_identifier` | MII project identifier (used in `DocumentReference.masterIdentifier`) |
| `transfer.organization_identifier` | Organization identifier (used in `DocumentReference.author`) |

### `s3` (s3_upload only)

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `s3.bucket` | string | — | Target bucket name (required) |
| `s3.region` | string | — | AWS region (required, for example `eu-central-1`) |
| `s3.access_key_id` | string | — | S3 access key (required) |
| `s3.secret_access_key` | string | — | S3 secret key (required) |
| `s3.endpoint` | string | — | Custom endpoint URL for S3-compatible stores. Leave empty for AWS S3. Must be `http://` or `https://`. |
| `s3.use_path_style` | bool | `false` | Use path-style addressing (required for MinIO and many S3-compatible stores) |
| `s3.timeout` | duration | `PT30M` | Per-request timeout (ISO 8601 or Go duration format) |

## Authentication

For FHIR send modes (`direct_resource_load`, `transfer_load`), choose one method:

**Basic Auth:**
```yaml
auth:
  username: "${FHIR_USER}"
  password: "${FHIR_PASSWORD}"
```

**OAuth 2.0 Client Credentials:**
```yaml
auth:
  oauth_issuer_uri: "${OAUTH_ISSUER}"
  oauth_client_id: "${OAUTH_CLIENT_ID}"
  oauth_client_secret: "${OAUTH_CLIENT_SECRET}"
```

**API Key:**
```yaml
auth:
  api_key: "${FHIR_API_KEY}"
  api_key_header: "x-api-key"   # optional; this is the default
```

The API key goes in its own header, not in `Authorization`. Thus you can set it
together with Basic Auth or OAuth 2.0. Basic Auth and OAuth 2.0 both set
`Authorization`; use one of them only.

For `s3_upload`, the `auth` block is optional and only used for upstream proxy auth (see [S3 Upload → Authentication](#authentication-1)). The S3 API itself is always authenticated via the keys under `s3.*`. Proxy auth supports `username`/`password` only: in `s3_upload` mode Aether ignores `oauth_*`, `api_key` and `api_key_header`, and logs a warning at config load that names the ignored keys.
