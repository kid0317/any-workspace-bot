# Security

## Operating boundary

Any Workspace Bot is intended for a single trusted operator and trusted Feishu participants. Native agents can run commands, read/write files beyond the workspace and access the network with the service OS user's privileges. Workspace routing and per-run tool binding are not an OS security sandbox.

Use a dedicated, unprivileged OS account and appropriately isolated machine. Keep the local HTTP/admin endpoint on loopback; it has no public-user authentication system. Do not expose it directly to the Internet or add the bot to untrusted public groups.

Feishu credentials, model keys, OAuth files, tool-result encryption keys, messages and files belong in ignored private directories. Preserve encryption keys for historical reads and backups. Never source the literal env file. Do not commit a backup or copy one engine's credentials into another engine's config.

Failures with unknown external side effects are not automatically retried. Read back external state before repeating a send, upload, document write or schedule change.

## Reporting a vulnerability

Use the repository's GitHub private vulnerability reporting feature when enabled. Otherwise open a minimal issue asking for a private reporting channel, without credentials, exploit payloads, personal messages or affected documents. Do not post sensitive evidence publicly.

Only the current main branch is maintained. There is no guaranteed response SLA. Third-party CLI/SDK vulnerabilities and account restrictions also need to be reported to their respective providers.
