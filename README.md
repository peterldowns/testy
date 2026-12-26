# Testy

Put the helpers your team uses every day next to the ones you write yourself. Here's what a handler test looks like with Testy copied into `example.com/shop/internal/testy` and one local helper, `Status`:

```go
import (
    "net/http"
    "net/http/httptest"
    "testing"

    "example.com/shop/internal/testy/assert"
    "example.com/shop/internal/testy/check"
)

func TestCreateOrder(t *testing.T) {
    w := httptest.NewRecorder()
    createOrder(w, httptest.NewRequest(http.MethodPost, "/orders", nil))

    assert.Status(t, http.StatusCreated, w)
    check.Equal(t, "/orders/42", w.Header().Get("Location"))
    check.JSONEqual(t, `{"id":42}`, w.Body.String())
}
```

If the handler rejects the request, `assert` stops the test with `t.FailNow`. Otherwise, you see **both** header and body failures in one run. `check` reports failures with `t.Error` and returns a `bool`, so you can also write `if check.NoError(t, err) { ... }`.

## Bring Testy into your module

For a [release](https://github.com/peterldowns/testy/releases) that includes the CLI, replace `vX.Y.Z` with its tag in `go install github.com/peterldowns/testy/cmd/testy@vX.Y.Z`. Alternatively, download the matching `testy-<os>-<arch>` binary, verify it against `checksums.txt`, and install it as `testy` on your `PATH`.

For the current checkout, including changes not yet released, build from source:

```sh
tools=$(mktemp -d)
go build -o "$tools/testy" ./cmd/testy
export PATH="$tools:$PATH"
```

Then run the CLI inside the module that owns your tests:

```sh
cd /path/to/your/module
testy sync
go mod tidy
```

`testy sync [destination]` defaults to `internal/testy`. Paths are relative to the Go module root, even when you run the command in a subdirectory. For example, `testy sync pkg/testy` creates packages under `pkg/testy`; use that same destination for subsequent commands. Sync rewrites imports to your module path. Commit the copied code, manifest, `TESTY_LICENSE`, and `TESTY_SKILL.md` with your module changes.

**Prefer a library dependency?** Run `go get github.com/peterldowns/testy@latest` and import `github.com/peterldowns/testy/check` and `github.com/peterldowns/testy/assert` directly. Use a checkout or a release containing the APIs you need. You don't need the CLI for direct imports.

## Write one check, get both forms

Add `internal/testy/check/status.go` in your module. Keep team code in separate files, outside the managed `test_*.go` names. Use a regular `.go` file, not a `_test.go` file, so other packages can import it.

```go
package check

import (
    "net/http/httptest"

    "example.com/shop/internal/testy/common"
)

func Status(t common.T, want int, w *httptest.ResponseRecorder) bool {
    t.Helper()
    return Equal(t, want, w.Code)
}
```

Run `testy generate` to create the missing `assert.Status` wrapper in `assert/test_generated.go`. Run `testy lint` to find missing wrappers. Both take an optional destination: `testy generate [destination]` and `testy lint [destination]`. Edit the check, not the generated wrapper.

`t.Helper()` points failures back to the test. For a 400 response where you expected 201, the important part of the equality diff is:

```diff
--- want
+++ got
- 201
+ 400
```

Watch for import cycles. If `check` imports `orders`, an in-package `orders` test can't import `check`. Use an external `orders_test` package, pass simpler values to the helper, or keep it local to the package's tests.

## Upgrade and review

Install or build the CLI at the revision you want, then run:

```sh
testy sync --diff       # preview changes
testy sync --check      # check for drift without writing, useful in CI
testy sync              # refresh managed files
testy generate
testy lint
go mod tidy
```

Review the diff and run your affected tests. Keep the manifest with the managed files across upgrades. Once a release includes the CLI, pin it by replacing `<release>` in `go run github.com/peterldowns/testy/cmd/testy@<release> sync [destination]` (omit the brackets).

## Helper reference

Every row works in both `check` and `assert`. Pass `t` first. Generic comparisons keep operand types consistent. `opts...` are optional [go-cmp](https://pkg.go.dev/github.com/google/go-cmp/cmp) options, not failure messages.

| Call after the package name | Passes when |
| --- | --- |
| `True(t, x)` / `False(t, x)` | `x` is true / false |
| `Equal(t, want, got, opts...)` / `NotEqual(t, want, got, opts...)` | Deep comparison matches / differs |
| `LessThan(t, a, b)` / `LessThanOrEqual(t, a, b)` | `a < b` / `a <= b` |
| `GreaterThan(t, a, b)` / `GreaterThanOrEqual(t, a, b)` | `a > b` / `a >= b` |
| `Nil(t, v)` / `NotNil(t, v)` | Value is nil / non-nil, including typed nils in the nil case |
| `Zero(t, v)` / `NotZero(t, v)` | Value is / isn't its Go zero value |
| `Error(t, err)` / `NoError(t, err)` | `err != nil` / `err == nil` |
| `ErrorIs(t, err, target)` / `NotErrorIs(t, err, target)` | `errors.Is` matches / doesn't match |
| `ErrorAs(t, err, target)` / `NotErrorAs(t, err, target)` | `errors.As` matches / doesn't match; pass a pointer such as `&pathErr` for `var pathErr *fs.PathError` |
| `EqualError(t, err, message)` / `ErrorContains(t, err, substr)` | Non-nil error's text equals `message` / contains `substr` |
| `In(t, item, slice, opts...)` / `NotIn(t, item, slice, opts...)` | Slice contains / doesn't contain a matching element |
| `ElementsMatch(t, want, got, opts...)` | Same elements in any order, including duplicate counts |
| `HasKey(t, m, key)` | Map contains the key, even if its value is zero |
| `Contains(t, s, substr)` | String contains the substring |
| `JSONEqual(t, want, got, opts...)` | JSON strings decode to equal values; object key order doesn't matter |

`assert.NoFailures(t)` stops after any previous failure. Pass `func()` stages to check for failure between stages. `assert.NoErrors(t)` also accepts `func() error` stages and stops on a returned error.

Import the root `testy` package for `testy.Comment(t, format, args...)`, which returns a `common.T` with failure context, and `testy.EquateErrorMessages()`, an opt-in `cmp.Option` for comparing errors by text.

## Moving from Testify

**Testify `assert` becomes `check`; Testify `require` becomes `assert`.** Keep conditional checks and fatal prerequisites intact. Move message arguments to the first parameter:

```go
// Before: require.Equal(t, want, got, "order %d", id)
assert.Equal(testy.Comment(t, "order %d", id), want, got)
```

- Replace `InDelta` on like-typed floats with `Equal(t, want, got, cmpopts.EquateApprox(0, delta))` and `WithinDuration` with `Equal(t, want, got, cmpopts.EquateApproxTime(delta))`. Import `github.com/google/go-cmp/cmp/cmpopts`.
- Choose `Contains`, `In`, or `HasKey` by container type. Don't replace `Empty` with `Zero` blindly: an allocated empty slice isn't nil.
- An `error` holding a typed nil pointer is a non-nil interface. Keep `NoError` distinct from `Nil`. Preserve error identity, type, and exact text checks rather than weakening them to `Error` or substring checks.
- Review `go-cmp` behavior for `Equal` methods and unexported fields. Don't ignore fields just to make the test pass.

There is no AST codemod. Migrate one package at a time using [the migration skill](SKILL.md). `testy skill` prints `SKILL.md`; synced projects also have `TESTY_SKILL.md`.

## Development

Install [mise](https://mise.jdx.dev/), review the repository configuration, then run `mise trust` and `mise install` from the repository root.

```sh
mise run build                 # bin/testy
mise run test                  # run tests with the race detector
mise run test -- ./cmd/testy -run TestSync
mise run lint                  # golangci-lint and Testy's wrapper checks
mise run tidy                  # update Go module files
mise run snapshot              # build local release artifacts in dist/ without publishing
```

On pull requests and pushes to `main`, CI runs the build, tests, lint, and tidy tasks and checks that lint and tidy leave the checkout clean.

## Releasing

The Go library and CLI share one module and one `vX.Y.Z` tag. There is no separate `cmd/testy` tag.

1. Run `mise run update-version vX.Y.Z` with the new version. Commit the resulting `VERSION` file (which contains `X.Y.Z` without the `v`) and merge through CI.
2. From a clean checkout of the merged commit, run `mise run tag`. This creates only the local tag.
3. Push that tag with `git push origin "v$(cat VERSION)"`.

Pushing a `v*` tag triggers the release workflow. It checks the tag against `VERSION` before GoReleaser publishes a GitHub release with raw macOS and Linux binaries for amd64 and arm64 and SHA-256 checksums. The same tag selects the library with `go get github.com/peterldowns/testy@vX.Y.Z`.
