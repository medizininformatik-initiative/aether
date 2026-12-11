# CLI Commands

Reference for Aether CLI commands.

## Global Options

```bash
aether [global-options] <command> ...
```

- `--verbose, -v` - Enable verbose logging
- `--help, -h` - Show help
- `--version` - Show version

Every subcommand that needs configuration takes the path to `aether.yaml` as
its first positional argument. There is no `--config` flag and no implicit
discovery of `./aether.yaml` or `~/.config/aether/aether.yaml`.

## Pipeline Commands

### `aether pipeline start`

Start a new pipeline job.

```bash
aether pipeline start <config> <crtdl> [input] [options]
```

**Arguments:**
- `<config>` - Path to `aether.yaml` (required, first positional)
- `<crtdl>` - CRTDL JSON file (required, second positional)
- `[input]` - Optional import-step input:
  - omitted: torch_import submits the CRTDL; local_import uses `--dir`/config
  - local directory (local_import)
  - HTTP(S) URL (http_import)
  - TORCH result URL (torch_import; auto-detected from URL shape)

**Options:**
- `--no-progress` - Disable progress indicators
- `--dir PATH` - Directory for local import (overrides config)
- `--allow-http-crtdl` - Acknowledge that HTTP data may not match the CRTDL query (required when `http_import` is enabled)
- `--cohort-file PATH` - Text file with one patient ID in each line. TORCH extracts only these patients and does not select a cohort from the CRTDL. Permitted only when the job submits the CRTDL to TORCH. See [Cohort file](../guides/steps/torch-import.md#cohort-file)

**Examples:**
```bash
# TORCH extraction with CRTDL
aether pipeline start aether.yaml crtdl.json

# TORCH extraction of the patients in a cohort file
aether pipeline start aether.yaml crtdl.json --cohort-file patients.txt

# Direct TORCH URL (skip extraction, poll and download results)
aether pipeline start aether.yaml crtdl.json "https://torch.example.com/fhir/extraction/result-123"

# Local import with CRTDL for flattening (dir from flag)
aether pipeline start aether.yaml crtdl.json --dir /path/to/data

# Local import with CRTDL for flattening (dir as positional)
aether pipeline start aether.yaml crtdl.json /path/to/data

# HTTP download piped through flattening
aether pipeline start aether.yaml crtdl.json https://example.com/fhir/data.ndjson --allow-http-crtdl

# Disable progress bars
aether pipeline start aether.yaml crtdl.json --no-progress
```

### `aether pipeline status`

Check pipeline job status.

```bash
aether pipeline status <config> <job-id>
```

**Output:**
- Job ID and status
- Current step
- Progress per step (files, bytes)
- Error messages if failed

**Example:**
```bash
aether pipeline status aether.yaml abc-123-def
```

### `aether pipeline continue`

Resume a paused or failed pipeline.

```bash
aether pipeline continue <config> <job-id> [options]
```

**Use cases:**
- Resume after terminal close
- Continue after fixing errors
- Resume from wait step after placing files in wait directory

**Options:**
- `--no-progress` - Disable progress indicators

**Examples:**
```bash
# Resume failed job
aether pipeline continue aether.yaml abc-123-def

# Resume from wait step (after placing files)
aether pipeline continue aether.yaml abc-123-def

# Resume without progress bars
aether pipeline continue aether.yaml abc-123-def --no-progress
```

## Send Command

### `aether send`

Send the CSV files of a directory with the `services.send` settings.

```bash
aether send <config> <dir> [--job <job-id>]
```

The command needs no CRTDL and no pipeline job. It reads the files in place and makes no copy of them. It writes nothing into `<dir>`. It ignores the `pipeline` section of the configuration, so a file with only `services.send` and `jobs_dir` is sufficient.

**Arguments:**
- `<config>` - Path to `aether.yaml` (required)
- `<dir>` - Directory with the CSV files (required)

**Rules:**
- The command sends each file below `<dir>` whose name ends in `.csv`, in any letter case. It does not send other files.
- The command follows symbolic links to files and to directories. A link loop, a link to nothing, and a directory without CSV files are errors.
- `send_as` must be `transfer_load` or `s3_upload`. `direct_resource_load` is an error.
- With `transfer_load`, the name of each zip entry is the path relative to `<dir>`. The ID of each Binary is made from the job ID and the path relative to `<dir>`.
- With `s3_upload`, the S3 key is the job ID and the path relative to `<dir>`.

**Job directory:**

Each run creates a job directory under `jobs_dir`. It holds `source.json`, `job.log`, and a manifest of the send. The manifest is `transfer_manifest.json` with `transfer_load` and `upload_manifest.json` with `s3_upload`. `source.json` records the name, size, and SHA-256 hash of each file. The command prints the job ID and the command to resume the run. These jobs have no `state.json`, so `aether job list` does not show them.

**Options:**
- `--job <job-id>` - Resume an earlier run. The command compares the files with `source.json` and stops with an error when they differ. It sends nothing when the run is complete. The manifest lets the run skip the files that are already on the server or in the bucket. With `transfer_load`, the Binary and DocumentReference IDs are made from the job ID and the file name, so the run uses the IDs of the first run.

**Examples:**
```bash
# Send all CSV files below ./csv
aether send aether.yaml ./csv

# Resume an earlier run
aether send aether.yaml ./csv --job 20250101_1200_3f2a9c1e-7b4d-4e8a-9c6f-1d2e3f4a5b6c
```

## Job Commands

### `aether job list`

List all pipeline jobs.

```bash
aether job list <config>
```

**Output columns:**
- JOB ID - Job ID (`YYYYMMDD_HHMM_UUID`)
- STATUS - completed/in_progress/failed/pending/stopped/waiting
- STEP - Current step
- FILES - Total files processed
- AGE - Time since creation

**Status symbols:**
- `✓` - Completed
- `→` - In progress
- `✗` - Failed
- `○` - Pending
- `■` - Stopped
- `‖` - Waiting at the wait step

**Stopped jobs:**

A job becomes `stopped` when its process ends before the pipeline is complete.
Aether finds this in two ways:

1. If you press Ctrl+C two times in 5 seconds, or the process receives SIGTERM,
   Aether writes the `stopped` status to the state file before it exits. The
   first Ctrl+C only shows `Press Ctrl+C again within 5s to quit`, and the
   pipeline continues. A Ctrl+C after more than 5 seconds shows the request
   again.
   The stop does not cancel the work on the services: a TORCH extraction
   continues on the TORCH server, and `pipeline continue` re-attaches to it.
   If the job has a TORCH extraction, the stop shows the TORCH job ID and the
   `aether job stop <config> <job-id>` command that cancels it. A TORCH submit
   that is in progress at the stop has no handle yet, thus it gets no hint.
2. If the process dies without a chance to write, for example from SIGKILL, a
   crash, or a power loss, the state file keeps `in_progress`. `job list` and
   `pipeline status` then test the job lock. If no process holds the lock, they
   show the job as `stopped`.

Both commands only read. They do not change the state file in the second case.

After its checks of the services, `pipeline start` warns about each other
stopped job whose TORCH job can still run. The warning names the job, the TORCH
job ID, and the commands to continue the job or to cancel the TORCH job. The
warning does not stop the start. After the cancel, `aether job stop` removes the
TORCH job ID from the state file, or it records that the TORCH job is in a final
state. Thus the warning does not show that job again.

A `stopped` job is not terminal. Continue it:

```bash
aether pipeline continue aether.yaml <job-id>
```

A `waiting` job also has no live process, but that state is intended: the wait
step paused the job. Continue it with the same command.

::: warning State file compatibility
The `stopped` and `waiting` job statuses are new. An older Aether binary rejects
a state file that holds one of them, and `job list` skips that job with a
warning. Do not change to an older version while jobs are in these states.
:::

**Example:**
```bash
aether job list aether.yaml
```

### `aether job run`

Execute a specific pipeline step manually.

```bash
aether job run <config> <job-id> --step <step-name>
```

**Options:**
- `--step` - Step to execute (required)
- `--apply-config` - Apply the config file to the job (see "Configuration of
  the job" below)
- `--clean` - Delete the output of the step and of all later steps, then run
  the step, also when the step is completed (see "Output of a re-run" below)
- `--force` - Deprecated alias. It allows a run of a completed step, like
  `--clean` but without a deletion, and it applies the config file to the job,
  like `--apply-config`. The command prints a warning. A later release removes
  `--force`.

**Valid steps:** `torch`, `local_import`, `http_import`, `dimp`, `validation`, `flattening`, `send`

**Re-running completed steps:** An already-completed step is not run again
unless `--clean` is passed. Without `--clean`, the command fails fast with
`step '<step>' already completed; pass --clean to delete its output and run it
again` and a non-zero exit. This is a pre-execution guard — nothing runs, so
job state is left untouched. `--apply-config` does not allow the run of a
completed step. The command stops before it applies the config file.

With `--clean`, the step is reset to pending and re-run. **Every step ordered
after it is also reset to pending**, because re-running a step invalidates the
output the later steps consumed (outputs are not diffed, so this is
conservative). The command itself re-runs only the target step; the invalidated
downstream steps stay pending until you re-run them — either with another `job
run --step` or by resuming the pipeline.

**Output of a re-run:** The steps `dimp` and `validation` skip each input file
that already has an output file. This lets an interrupted run continue. Thus a
re-run that keeps the old output does not process the files again.

- The deprecated `--force` without `--clean` stops with an error when the step
  is completed and the output directory of the step or of a later step is not
  empty. These are the directories that `--clean` deletes. The error names
  each such directory and `--clean`. This applies to all steps. Nothing
  changes: the command stops before the preflight checks and before it applies
  the config file. `--force` never deletes output.
- `--clean` deletes the content of the output directory of the step and of
  every later step, then runs the step. Before the deletion, the command shows
  the directories. It also sets the step and every later step to pending. The
  directories stay, empty. If an output directory is a symbolic link,
  `--clean` deletes the content of the link target.
- When stdout is a terminal, `--clean` waits 5 seconds with a countdown after
  it shows the directories. Press Ctrl-C in this time to stop the command
  before it changes the job state or the files. An `aether job stop` in this
  time also stops the command before it changes anything. A run without a
  terminal does not wait. It also stops, and deletes nothing, when
  `aether job stop` asks for a stop before the deletion.
- `--clean` records the directories in `state.json` before it deletes. If the
  deletion stops before it is complete, the next `job run` or
  `pipeline continue` first deletes the content of these directories, then
  runs the step.
- `--clean` does not delete the files `transfer_manifest.json` and
  `upload_manifest.json` in the job directory. Thus the `send` step does not
  send a file again if the target already accepted a file with the same name
  and the same content.
- `--clean` runs a completed step again with new output. It does not apply the
  config file. To do both, use `--apply-config --clean`.
- `--clean` also works on a step that is not completed. For example, it
  deletes the partial output of a failed step.
- `--clean` does not delete a wait directory (`<step>_wait`) of a wait step
  after the step. If such a directory has content, the command stops, names
  the directory and deletes nothing. Move or delete its content first.
- Without `--clean`, `job run` on a step that is not completed and
  `pipeline continue` keep the output and continue file by file.

**Configuration of the job:** The job keeps a copy of the configuration in its
state file `state.json`. The step and the preflight checks read this copy, not
the config file. Thus a change in the config file has no effect on a job that
already exists, unless you apply it.

- Without `--apply-config`, the command compares the config file with the copy. If they
  differ, the command stops before the preflight checks and before the step. It names the keys that differ, for example
  `services.dimp.url`. It never prints values, because the configuration holds
  credentials.
- With `--apply-config`, the command replaces the copy with the config file.
  It does this before the preflight checks. On a completed step, it does this
  only with `--clean`. It names the keys that change, but not their values. The step then runs with the new values,
  and `state.json` keeps them.
- The command loads the job and compares it only while it holds the job lock.
  Thus it does not use a job state that another process changed.
- The comparison covers the whole configuration, including the changes that
  `AETHER_` environment variables make. A value that only an environment
  variable changes is a difference too.
- A key that an older version of aether did not write to `state.json` counts
  with its default value. It is no difference when the config file gives the
  same value.
- The command uses the `jobs_dir` from which it loaded the job: the `jobs_dir`
  of the config file. It does not compare it with the `jobs_dir` in the copy,
  and `state.json` keeps it after the run.
- `pipeline.enabled_steps` cannot change for an existing job. The command
  refuses a config file that changes it, also with `--apply-config`. The error does
  not suggest `--apply-config`. The `enabled_steps` of the file must name the same
  steps as the job, in the same order. The error names the steps of the job
  and the steps of the file.
- The start flags `--dir` and `--anonymization-config` write into the copy,
  and the job records their values in `state.json`. If the config file sets no
  value for `services.local_import.dir` or `services.dimp.anonymization_config`,
  the value of the flag stays. This is no difference, also with `--apply-config`. A
  value that came from the config file does not stay: if you remove it from the
  file, the key is a difference, and `--apply-config` empties it. If the config file
  sets a different value, that value is a difference. `--apply-config` applies it and
  forgets the value of the flag.
- A job from an older version of aether has no record of its start flags. The
  command keeps the stored value of these two keys when the config file sets
  none, and prints a note that names the key.

`aether pipeline continue` does not apply the config file. It uses the copy.

**Job status after a manual run:** The job-level status is always derived from
its steps. While a re-run runs, the job reads `in_progress` (visible in
`aether pipeline status`). After it finishes, the status is re-derived: the job
returns to `completed` only if every step is completed — so re-running the last
step completes the job, while re-running an earlier step leaves it `in_progress`
until the invalidated downstream steps re-run. Likewise, a manual run that
finishes the last outstanding step sets the job to `completed`.

After the command exits, no process runs the job. Thus a job left mid-pipeline
holds `in_progress` in the state file, but `job list` shows it as `stopped`.

**Examples:**
```bash
# Run DIMP step manually
aether job run aether.yaml abc-123-def --step dimp

# Run import step manually
aether job run aether.yaml abc-123-def --step local_import

# Apply a corrected config file to the job and run the step with it
aether job run aether.yaml abc-123-def --step dimp --apply-config

# Delete the output of dimp and of all later steps, then run dimp again,
# also when dimp is completed
aether job run aether.yaml abc-123-def --step dimp --clean
```

### `aether job stop`

Stop a job for good and cancel its TORCH job.

```bash
aether job stop <config> <job-id>
```

If a process runs the job, the command asks that process to stop and waits
until the process ends. The process records the status `stopped`, cancels the
TORCH job, and exits with code 143. If the process does not record the stop in
30 seconds, the command fails. After the record, the command waits until the
process ends. The command asks the process with a marker file `.stop` in the job
directory. It does not send a signal, thus it also works on Windows. The command
removes the marker when it ends.

When no process runs the job, the command holds the job lock and sets the
status to `stopped` itself. This also applies when the process of the job ended
without a record of the stop, for example after SIGKILL.

A running process stops a job in any state that is not `completed` or `failed`,
also a job with the status `waiting` or `pending`.

If the torch step waits for a TORCH job, Aether cancels that TORCH job with
`POST /fhir/Task/{id}/$cancel`. The cancel sends one request, or two after a
`404` or `409`, and waits at most 5 seconds in total, also for the OAuth2 token. After the process of the job ends, the
command sends the cancel again, thus it knows the result. If TORCH answers
`410`, the TORCH job does not exist, and the cancel counts as done. If TORCH
answers `404`, Aether reads the status URL of the TORCH job. The cancel counts
as done only if the status URL also answers `404` or `410`, because a TORCH
server or a proxy without the `$cancel` route also answers `404`. If TORCH
answers `409`, the TORCH job is completed, failed, or deleted. Then the cancel
counts as done, and Aether reads the TORCH job status from
`GET /fhir/Task/{id}`. If the TORCH job failed or was deleted, Aether removes
the TORCH handle, thus `aether pipeline continue` submits a new extraction.
In all other cases, the TORCH handle stays, and `aether pipeline continue`
re-attaches to the TORCH job and downloads a completed result. The state file
records that the TORCH job does not run, thus `aether pipeline start` does not
warn about it. If the cancel
fails, the job stays `stopped` and the TORCH job runs until it ends. The
command then prints an error and exits with a non-zero code.

::: warning The cancel does not delete the TORCH job
The cancel only stops the TORCH job. The TORCH server keeps the TORCH job and
its data on its disk. Aether does not delete them. After a cancel, the command
shows the ID of the cancelled TORCH job:

```
TORCH job <torch-job-id> is cancelled. The cancel does not delete it: the TORCH server keeps the TORCH job and its data.
```
:::

A job that is `completed` or `failed` cannot be stopped. The command then prints
an error and exits with a non-zero code. This also applies when the job ends on
its own while the command waits.

`aether pipeline continue` starts the stopped job again. The cancel removed the
TORCH handle from the state file, thus `continue` submits a new extraction.

**Examples:**
```bash
# Stop a job
aether job stop aether.yaml abc-123-def

# Start it again with a new TORCH extraction
aether pipeline continue aether.yaml abc-123-def
```

## Other Commands

### `aether completion`

Generate shell completion scripts.

```bash
aether completion <shell>
```

**Shells:** `bash`, `zsh`, `fish`, `powershell`

**Examples:**
```bash
# Generate bash completions
aether completion bash > /etc/bash_completion.d/aether

# Generate zsh completions
aether completion zsh > "${fpath[1]}/_aether"
```

### `aether help`

Show help information.

```bash
aether help [command]
```

**Examples:**
```bash
aether help
aether help pipeline
aether help pipeline start
```

## Configuration Loading

The path to `aether.yaml` is the first positional argument of every command
that needs configuration; Aether does not auto-discover it. CLI flags and
`AETHER_*` environment variables still override individual values from the
file.

## Environment Variables

Text values in the configuration file can refer to environment variables with
`${VAR}`. A bare `$VAR` stays as it is, and an unset `${VAR}` stops the config
load. See the [Configuration Reference](./config-reference.md):

```yaml
services:
  torch:
    username: "${TORCH_USERNAME}"
    password: "${TORCH_PASSWORD}"
```

## Next Steps

- [Configuration Reference](./config-reference.md) - All configuration options
- [Pipeline Steps](../guides/pipeline-steps.md) - Step details
