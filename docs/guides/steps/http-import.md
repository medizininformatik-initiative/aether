# HTTP Import

Downloads FHIR NDJSON files from an HTTP/HTTPS URL.

## Configuration

```yaml
pipeline:
  enabled_steps:
    - http_import
```

## Usage

```bash
aether pipeline start aether.yaml crtdl.json https://example.com/fhir/Patient.ndjson
```

## Notes

- Every `aether pipeline start` invocation requires a CRTDL JSON as the second positional argument, even when the import URL already points at the data — the CRTDL is used by downstream steps such as flattening.
- The HTTP(S) URL is provided as the third positional argument and overrides any local-import configuration.
- HTTP import bypasses TORCH's CRTDL guarantees. Each time `http_import` is enabled, Aether prints a warning that the downloaded data possibly does not agree with the CRTDL query.
- The flag `--allow-http-crtdl` is deprecated and has no effect. Aether accepts it for one more release and prints a deprecation note.
- Both HTTP and HTTPS URLs are supported; downloads land in the job directory.