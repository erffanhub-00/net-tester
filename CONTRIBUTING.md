# Contributing

Thanks for helping improve net-tester.

## Development

- Go version: see `go.mod`.
- Build: `go build ./...`
- Vet: `go vet ./...`
- Test: `go test ./...`

The GUI is Windows-only (`cmd/net-tester-gui`); the engine and report packages are cross-platform and must stay testable without a real network or a specific host machine. Inject environment inputs (proxy variables, network interfaces) in tests instead of depending on the runner.

Keep `README.md` (English) and `README_fa.md` (Persian) in sync, including the language-switch link at the top and the `## Me` block at the end.
