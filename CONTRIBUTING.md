# Contributing

Start with [README](README.md) and [architecture](docs/architecture.md). Small bug reports, documentation fixes and focused pull requests are welcome. Before a larger feature, open an issue describing the user problem and proposed scope.

## Local checks

Go1.23+ and Python3.10+ are sufficient for offline unit tests; install engine SDKs only for the route you exercise.

```bash
go build ./...
go vet ./...
go test ./... -race -count=1
python3 -m unittest discover -s runners -p 'test_*.py'
python3 -m unittest discover -s scripts -p 'test_*.py'
bash scripts/test_bot_controller.sh
git diff --check
python3 scripts/check_public_tree.py
```

The default tests use synthetic inputs, fakes and loopback services. MySQL and model-account tests are opt-in; never point them at a running personal deployment. See [verification](docs/verification.md).

Use gofmt, parameterized SQL and structured logs. Add a meaningful regression test for a bug. Numbered migrations are append-only. Keep runtime/provider identities fixed in tests; do not hide a failed resume with a new session or provider fallback.

## Pull requests

Describe the concrete problem, resulting behavior, validation, and remaining boundaries. Do not include secrets, actual Feishu IDs/content, transcripts, raw traces or private deployment paths. Use placeholder/synthetic fixtures. Keep credentials in ignored local files, not command-line arguments or screenshots.

Do not bundle unrelated formatting or architecture changes. Feature changes should receive a small independent design/code/validation review; documentation-only work does not require paid model or Feishu calls. Security issues should follow [SECURITY](SECURITY.md) rather than a public issue containing sensitive details.
