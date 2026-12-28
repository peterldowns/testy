# CLI and syncing guide

Testy supports local packages and custom assertions, so you can extend your test setup while keeping your project-specific checks close to the code.

## Try it without Postgres

Build the CLI from a Testy checkout containing `cmd/testy`:

```sh
tools=$(mktemp -d)
go build -o "$tools/testy" ./cmd/testy
export PATH="$tools:$PATH"
```

Now make a scratch module. To use an existing module instead, `cd` into it,
skip the first two lines, and substitute your module path for `example.com/shop`.

```sh
cd "$(mktemp -d)"
go mod init example.com/shop
testy sync
go mod tidy
```

Put this in `invoice.go`:

```go
package shop

import "time"

type Invoice struct {
	ID         int64
	TotalCents int64
	CreatedAt  time.Time
	Currency   string
}
```

Here's the entire helper. Put it in `internal/testy/check/invoice.go`:

```go
package check

import (
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"example.com/shop"
	"example.com/shop/internal/testy/common"
)

func Invoice(t common.T, want, got shop.Invoice) bool {
	t.Helper()
	createdAt := cmp.FilterPath(func(p cmp.Path) bool {
		return p.String() == "CreatedAt"
	}, cmpopts.EquateApproxTime(time.Microsecond))
	return Equal(t, want, got, createdAt)
}
```

Why bother with `FilterPath`? Without it, the tolerance would apply to *every*
`time.Time` in the invoice. I didn't say you could change `DueAt`.

```sh
testy generate
testy lint
```

You can now use either `check.Invoice` or `assert.Invoice`. Try the generated
one in `invoice_test.go`:

```go
package shop_test

import (
	"testing"
	"time"

	"example.com/shop"
	"example.com/shop/internal/testy/assert"
)

func TestInvoice(t *testing.T) {
	want := shop.Invoice{
		ID: 42, TotalCents: 1234, Currency: "EUR",
		CreatedAt: time.Unix(100, 437),
	}
	got := want
	got.CreatedAt = got.CreatedAt.Truncate(time.Microsecond)
	got.TotalCents--
	got.Currency = ""

	assert.Invoice(t, want, got)
}
```

Run `go test .`. This test is supposed to fail. Look at the line number
(`t.Helper()` points you back to the test) and the diff (`-` is what you
wanted, `+` is what you got). Delete `got.TotalCents--` and `got.Currency = ""` and run it again.
The timestamps are still different, and the test passes.

### A few details about writing your own assertions

- Use a regular `.go` file, not a `_test.go` file, so other packages can import
  it. Leave `test_*.go` to Testy.
- [`common.T`](../common/t.go) is a small interface implemented by `*testing.T`.
  Call `t.Helper()` and, on failure, **both** report the error and return
  `false`. Returning `false` alone won't fail a test. Calling another check,
  like `Equal` above, takes care of both. `common.MockT` records failures and
  calls to `FailNow` without stopping your test, for testing your helpers.
- `testy generate` looks for exported functions in `check` returning a single
  `bool`. For each source file in `check` that needs wrappers, it writes a
  mirroring file `assert/test_generated_<source>` (for example,
  `check/invoice.go` becomes `assert/test_generated_invoice.go`, and
  `check/status_linux.go` becomes `assert/test_generated_status_linux.go`).
  Each wrapper calls `t.Helper()`, calls your check, and calls `t.FailNow()`
  if it returned `false`.
- Build constraints from OS/architecture filename suffixes, explicit
  `//go:build` and legacy `// +build` directives, and implicit `cgo` from
  `import "C"` are mirrored automatically so Go selects the matching wrappers
  for each build target—including inactive targets and disjoint same-name
  checks with different signatures. You can still override any check with a
  handwritten assertion using matching build constraints. `testy lint`
  validates types and handwritten signatures for the current build target and
  reports missing or stale generated files across all sources.
- Reserve `assert/test_generated.go` and `assert/test_generated_*.go` for
  `testy generate` (and `test_*.go` across the synced directory for Testy).
  `testy generate` refuses to overwrite edited or unstamped files in that
  namespace and cleans up obsolete files it generated (including old
  `assert/test_generated.go`).
- `package shop_test` is intentional. `check` imports `shop`, so a test in
  `package shop` can't import `check` without creating a cycle. Use an external
  test package, pass simpler values, or keep the helper local to those tests.

## Keeping your copy up to date

By default, `testy sync` puts the built-in core helpers and their related tests
in `internal/testy`. It doesn't copy the CLI or your own helpers from another
project. Your tests depend on go-cmp, not the upstream Testy module.

Commit the whole `internal/testy` directory, including the copied tests,
`.testy-sync.json` (note the leading dot: `git add internal/testy`, not
`internal/testy/*`), `TESTY_LICENSE`, `TESTY_SKILL.md`, your helpers and
generated wrappers. Commit the changes to `go.mod` and `go.sum`, too. That's
it. Nobody else needs to install the CLI to run `go test`.

`sync`, `generate` and `lint` take an optional destination, relative to the
**module root** even if you're in a subdirectory. For instance, use `testy sync
pkg/testy`, `testy generate pkg/testy` and `testy lint pkg/testy` together. Put
flags before the path, e.g. `testy sync --diff pkg/testy`.

To upgrade, build the revision you want (`testy version` prints the CLI version).
`testy sync --diff` compares your copy with the one **in that executable**.
It doesn't write anything. **It exits nonzero if there's a change.** Review the
diff, then, if you want the changes:

```sh
testy sync
go mod tidy
testy generate
testy lint
testy sync --check
```

Run the affected tests. Sync uses the version and file hashes in the manifest
to track its files. It won't take over an existing unmanaged file or overwrite
local edits. Move your changes to a separate file and restore the managed file
before retrying. If sync is interrupted, rerun the same command with the
**same CLI version** to finish the update. Edit the check, not the generated wrapper.

In CI, use the same pinned CLI as you used locally. `testy sync --check` reports
out-of-date files without writing them and exits nonzero on drift. `testy lint`
checks your local pairs. `testy help` lists the commands.

### Can I just use it as a library?

Yes. If you don't want to add functions to these packages, save yourself the
trouble of syncing them. `go get github.com/peterldowns/testy@latest` selects
the latest published library. Import `github.com/peterldowns/testy/check` and
`github.com/peterldowns/testy/assert`. Check the [published API](https://pkg.go.dev/github.com/peterldowns/testy)
for your version; `@latest` doesn't mean the tip of this branch.

For a [release](https://github.com/peterldowns/testy/releases) **that includes
the CLI**, substitute its tag for `vX.Y.Z` in `go install github.com/peterldowns/testy/cmd/testy@vX.Y.Z`
or run `go run github.com/peterldowns/testy/cmd/testy@vX.Y.Z sync` in your
module. Alternatively, verify the matching `testy-<os>-<arch>` binary against
`checksums.txt`, make it executable, and put it on your `PATH` as `testy`.

## Moving a package off Testify

**Don't just change the import path of `assert`.** You've just made every one
of those checks fatal, and a passing test won't tell you that. Convert a file
in order: Testify `assert` becomes `check` first, then Testify `require`
becomes `assert` second. Alias one of the imports if you need both libraries
in a file. Leave mocks and suites alone.

There's no codemod. [SKILL.md](../SKILL.md) is the migration checklist. `testy skill`
prints it; `sync` copies it to `TESTY_SKILL.md`. Look for `New(t)` receivers,
suite methods, import aliases, dot imports and your own wrappers, too.

- **Control flow.** Preserve guards like `if check.NotNil(t, user) { ... }`,
  short-circuiting and the order of prerequisites. As with `require`, only call
  `assert` in the goroutine running the test.
- **Messages.** Testy functions don't take extra failure message arguments
  (`opts...` are `cmp.Option` values). When a Testify message adds useful
  context, preserve it with `t.Run`, `t.Logf`, or by inspecting the `bool`
  returned by `check.*` and calling `t.Errorf` (for non-fatal checks) or
  `t.Fatalf` (for fatal assertions) on failure. Watch evaluation order if
  message expressions have side effects.
- **Equality.** `Equal[T]` takes two values of type `T`. Change an ID from
  `int64` to `string` and the compiler catches comparisons against an `int64`
  variable. Don't cast both sides to `any` to shut it up. Untyped constants
  can take the other argument's type. For pointer identity use `True(t, a == b)`.
- **Deep comparisons.** go-cmp uses applicable `Equal` methods (notably
  `time.Time.Equal`) and can panic on unexported fields, even inside a slice
  of errors made with `errors.New`. Decide whether you want `ErrorIs`,
  `ErrorAs`, `EqualError`, `ErrorContains`, `cmpopts.EquateErrors()` (for
  `errors.Is` inside structs or slices), or `testy.EquateErrorMessages()`. For
  your own structs or protobufs with unexported fields, reach for
  `cmp.AllowUnexported` or `protocmp.Transform()`. Two unrelated errors can
  have the same message. Don't ignore a field or switch to a substring just to
  get a pass.
- **Nil, zero and empty.** An `error` holding a typed nil pointer passes `Nil`
  but fails `NoError`. For `v := any(0)`, Testy's `NotZero(t, v)` passes:
  the interface isn't nil. Testify looks at the `int` inside. Check the concrete
  value if that's what matters. For `Len` use `Equal(t, n, len(xs))`; length
  zero accepts both nil and allocated empty slices, `Zero` on a slice doesn't.
- **Containers.** `Contains` / `NotContains(t, s, substr)` are for strings. For a
  slice use `In` / `NotIn(t, item, slice)` (note the order); for a map use
  `HasKey` / `NotHasKey(t, m, key)`. `JSONEq` becomes `JSONEqual` (with
  `NotJSONEqual` for inequality) for JSON strings, not byte-for-byte comparisons.
- **Tolerances.** With `Equal`, try `cmpopts.EquateApprox(0, delta)` for
  `InDelta` on like-typed floats and `cmpopts.EquateApproxTime(delta)` for
  `WithinDuration`. See [cmpopts](https://pkg.go.dev/github.com/google/go-cmp/cmp/cmpopts).
  Review mixed types, NaNs, infinities and zero times separately. Keep the old
  assertion or write a helper if the comparison would change.

Run the package's tests and its callers' tests again. Compare failures with
what you started with. Check the diff for lost context, skipped checks and
comparisons that got weaker. Remove Testify only when nothing uses it anymore.

## Helper reference

Every row is available in both [`check`](../check/) (returns `bool`) and
[`assert`](../assert/) (returns nothing). Pass `t` first, `want` before `got`.
`opts...` are optional [cmp.Option](https://pkg.go.dev/github.com/google/go-cmp/cmp#Option)
values, not failure messages.

| Call | Passes when |
| --- | --- |
| `True(t, x)` / `False(t, x)` | `x` is true / false |
| `Equal(t, want, got, opts...)` / `NotEqual(t, want, got, opts...)` | The values compare equal / unequal using go-cmp |
| `LessThan(t, a, b)` / `LessThanOrEqual(t, a, b)` | `a < b` / `a <= b` |
| `GreaterThan(t, a, b)` / `GreaterThanOrEqual(t, a, b)` | `a > b` / `a >= b` |
| `Nil(t, v)` / `NotNil(t, v)` | `v` is nil (including typed nils) / non-nil |
| `Zero(t, v)` / `NotZero(t, v)` | `v` is / isn't the zero value of its static type |
| `Error(t, err)` / `NoError(t, err)` | `err != nil` / `err == nil` |
| `ErrorIs(t, err, target)` / `NotErrorIs(t, err, target)` | `errors.Is(err, target)` is true / false, including wrapped errors |
| `ErrorAs(t, err, target)` / `NotErrorAs(t, err, target)` | `errors.As(err, target)` is true / false. A match sets the target in either case. Pass a valid pointer, e.g. `&e` for `var e *fs.PathError`. |
| `EqualError(t, err, message)` / `NotEqualError(t, err, message)` | The error is neither nil nor a typed nil, and its text equals / doesn't equal `message` |
| `ErrorContains(t, err, substr)` / `NotErrorContains(t, err, substr)` | The error is neither nil nor a typed nil, and its text contains / doesn't contain `substr` |
| `In(t, item, slice, opts...)` / `NotIn(t, item, slice, opts...)` | The slice contains / doesn't contain a matching element |
| `ElementsMatch(t, want, got, opts...)` / `NotElementsMatch(t, want, got, opts...)` | The slices have / don't have the same elements, including duplicate counts, in any order. Nil and empty match. Options apply to elements. |
| `HasKey(t, m, key)` / `NotHasKey(t, m, key)` | The map contains / doesn't contain the key, even if the value is zero |
| `Contains(t, s, substr)` / `NotContains(t, s, substr)` | The string contains / doesn't contain the substring |
| `JSONEqual(t, want, got, opts...)` / `NotJSONEqual(t, want, got, opts...)` | Each string encodes one valid JSON value and the decoded values compare equal / unequal. Object key order doesn't matter, array order does. Numbers decode as `json.Number` (not `float64`, so `cmpopts.EquateApprox` doesn't match them directly) and compare exactly by default. Options and diffs see the original spelling of each `json.Number`. |

Two more are only in `assert`:

- `assert.NoFailures(t)` stops the test if it's already failed. Useful after a
  bunch of independent checks, before doing anything that depends on all of
  them passing. Pass it `func()` arguments and it'll also check after each one.
- `assert.NoErrors(t)` does the same thing with `func() error` arguments and
  stops on a returned error, too.

The root [`testy`](../helpers.go) package provides:

- `testy.EquateErrorMessages()` returns a `cmp.Option` for comparing errors by
  text, even inside other values. Typed nil errors only match other typed nil
  errors. Use it when the message really is the contract.

The upstream package also exposes [`testy.Source()`](../embed.go), the `fs.FS`
used by the CLI. It isn't part of the synced copy.

## Development

The module declares Go 1.21. To use the same tools as CI, install
[mise](https://mise.jdx.dev/), review [the configuration](../.mise/config.toml),
and run these from the Testy repo:

```sh
mise trust
mise install
mise run build                    # bin/testy
mise run test                     # go test -race ./...
mise run test -- -run TestSync
mise run lint                     # golangci-lint and testy lint .
mise run tidy                     # go mod tidy
mise run snapshot                 # clean dist/ and build locally, no publishing
```

[CI](../.github/workflows/golang.yaml) builds, tests, lints and tidies pull requests
and pushes to `main`. The lint and tidy job expects a clean working tree. After
changing tool pins, run `MISE_LOCKED=0 mise install`, `MISE_LOCKED=0 mise lock`
and `mise install` and commit the updated lockfile.

## Releasing

The library and CLI share one module and one `vX.Y.Z` tag. There's no separate
`cmd/testy` tag.

1. Run `mise run update-version vX.Y.Z` with the new version. Commit `VERSION`
   (it contains `X.Y.Z`, without the `v`) and merge through CI.
2. From a clean checkout of the merged commit, run `mise run tag`. This creates
   the tag locally only.
3. Push that tag with `git push origin "v$(cat VERSION)"`.

The [release workflow](../.github/workflows/release.yaml) checks the `v*` tag
against `VERSION` before running [GoReleaser](../.goreleaser.yaml). It publishes
raw macOS and Linux binaries for amd64 and arm64 and SHA-256 checksums to
GitHub Releases. The same tag selects the library with
`go get github.com/peterldowns/testy@vX.Y.Z`.
