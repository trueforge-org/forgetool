# Forgetool checks

What CI runs, from `.github/workflows/`:

| Check | Command |
| --- | --- |
| Build | `go build -o /tmp/forgetool` |
| Tests | `go test ./... -race -covermode=atomic -coverprofile=<file outside the repository>` |
| Lint | `golangci-lint run --timeout=10m --enable-only=ineffassign,unused` |

- CI fails when the test output contains `[no test files]`: every new package needs a `_test.go` file.
- `golangci-lint` is not in the devcontainer. When it is missing, say that lint was left to CI.
- CI also checks `go mod tidy`: after changing dependencies, `go.mod` and `go.sum` must be tidy.
