# Any Workspace Bot contributor guidance

- Read README.md, docs/architecture.md and the relevant feature guide first. User-facing behavior, current code and reproducible evidence are authoritative; archived plans are not current instructions.
- This is a personal, single-host Go service with MySQL and optional Python engine runners. Prefer small changes to existing boundaries; do not add a distributed platform or new service by default.
- Preserve unrelated dirty work. Use focused patches, parameterized SQL, structured logs and append-only numbered migrations. Never modify a migration that may have run.
- Do not commit credentials, real configs, account/login files, messages, attachments, DB snapshots, runtime state or raw private traces. Keep fixtures synthetic. See docs/open-source-readiness.md.
- If `.private/operator/deployment-context.md` exists, read it before changing runtime/config/data: it contains the local operator's current deployment boundaries. It is not distributed with the repository.
- A running deployment is not a test fixture. Do not restart it, modify its data, or reuse its Feishu apps without task-specific authority. Never connect two receivers to one App.
- Freeze effective Profile/Workspace/Catalog per Run and scheduled-task version. Preserve NativeIDs on compatible resume; do not silently fall back to another provider/model, replay unknown side effects, or clear real sessions to make tests pass.
- Files/images are saved for Agent handling when native image transport is unavailable. A successful tool call or DB state alone does not prove user-visible delivery.
- Verify the smallest relevant set: go build ./..., go vet ./..., go test ./... -race -count=1; Python runner/setup checks; controller checks when lifecycle code changes. See CONTRIBUTING.md.
- For feature implementation, independently review design, completed code and the final validation plan for overdesign. Keep the reviews brief and actually simplify identified excess. Pure documentation changes need document checks, not invented TDD or runtime evidence.
- Real-engine, real-Feishu, MySQL, container and macOS checks are separate evidence. State what actually ran. External writes require the user's requested scope; verify delivery with independent readback.
- Keep local task reports under .private/; publish only reusable documentation and sanitized results. Do not push private development history or tags into a clean public repository.
