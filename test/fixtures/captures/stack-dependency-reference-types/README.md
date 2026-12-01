# Stack dependency reference types

ref: capture C165

Resolved: a reference added without `type` reads back `ENVIRONMENT_VARIABLE`.
`FILE_MOUNT` is accepted and stored, but the dependant's run does not mount a
file. The before-plan hooks in `ui-dependant-run-log.txt` find no
`capture-ref.txt` in `/mnt/workspace` or the project root, and `env` shows the
output as an environment variable named `capture-ref.txt`, beside the default
reference's `CAPTURE_ENV`.

The upstream stack's only configuration is a file mount holding one Terraform
output on a public repository with no Terraform files; no provider or resource
exists. Until the upstream applied, the dependant's run failed in job
assignment with a note naming each missing input (exchange 6). A file mounted
at `capture.tf` lands outside the project root (`/mnt/workspace/source`), so
the first force-applied run had no changes; with autodeploy off it still
stopped in `UNCONFIRMED` and then applied on confirmation (exchange 7). The
mount at `source/capture.tf` produced the output, and the next confirmed apply
uploaded it and ran the dependant to `FINISHED` (exchange 9).

The last exchange reads the account inventory after the P16 lab's cleanup.
