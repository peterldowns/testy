#!/bin/sh

set -eu

readonly REPOSITORY_URL="${TESTY_REPOSITORY_URL:-https://github.com/peterldowns/testy.git}"
readonly REF="${TESTY_REF:-main}"
DESTINATION="${1:-pkg/testy}"

die() {
	printf 'testy install: %s\n' "$*" >&2
	exit 1
}

command -v git >/dev/null 2>&1 || die "git is required"
command -v go >/dev/null 2>&1 || die "go is required"

case "$DESTINATION" in
	/*) die "destination must be relative to the Go module root" ;;
	*..*) die "destination must not contain '..'" ;;
esac

GOMOD=$(go env GOMOD)
[ -n "$GOMOD" ] && [ "$GOMOD" != /dev/null ] || die "run this command inside a Go module"

MODULE_ROOT=$(dirname "$GOMOD")
MODULE_PATH=$(sed -n 's/^module[[:space:]]\{1,\}//p' "$GOMOD" | head -n 1)
[ -n "$MODULE_PATH" ] || die "could not read the module path from $GOMOD"

# Normalize a leading ./ and trailing slashes for both filesystem and import paths.
DESTINATION=$(printf '%s' "$DESTINATION" | sed 's|^\./||; s|/*$||')
[ -n "$DESTINATION" ] || die "destination must not be the module root"

TARGET="$MODULE_ROOT/$DESTINATION"
IMPORT_PATH="$MODULE_PATH/$DESTINATION"
TMPDIR_PATH=$(mktemp -d "${TMPDIR:-/tmp}/testy-install.XXXXXX")
trap 'rm -rf "$TMPDIR_PATH"' EXIT HUP INT TERM

printf 'Cloning %s at %s...\n' "$REPOSITORY_URL" "$REF"
if ! git clone --quiet --depth 1 --branch "$REF" "$REPOSITORY_URL" "$TMPDIR_PATH/repository" 2>/dev/null; then
	# A commit SHA cannot be supplied to --branch, so fetch it explicitly.
	git -C "$TMPDIR_PATH" init --quiet repository
	git -C "$TMPDIR_PATH/repository" remote add origin "$REPOSITORY_URL"
	git -C "$TMPDIR_PATH/repository" fetch --quiet --depth 1 origin "$REF"
	git -C "$TMPDIR_PATH/repository" checkout --quiet FETCH_HEAD
fi

mkdir -p "$TARGET/check" "$TARGET/assert"

for file in check/check.go check/check_test.go \
	assert/assert.go assert/assert_test.go \
	assert/nofailures.go assert/nofailures_test.go; do
	[ -f "$TMPDIR_PATH/repository/$file" ] || die "upstream is missing $file"
	cp "$TMPDIR_PATH/repository/$file" "$TARGET/$file"
done

# Make copied packages and tests refer to one another locally. The common package
# intentionally remains an upstream dependency.
for file in \
	"$TARGET/check/check.go" "$TARGET/check/check_test.go" \
	"$TARGET/assert/assert.go" "$TARGET/assert/assert_test.go" \
	"$TARGET/assert/nofailures.go" "$TARGET/assert/nofailures_test.go"; do
	sed \
		-e "s|github.com/peterldowns/testy/check|$IMPORT_PATH/check|g" \
		-e "s|github.com/peterldowns/testy/assert|$IMPORT_PATH/assert|g" \
		"$file" > "$file.tmp"
	mv "$file.tmp" "$file"
done

gofmt -w "$TARGET/check"/*.go "$TARGET/assert"/*.go

printf 'Installed Testy as %s/{check,assert}\n' "$IMPORT_PATH"
printf 'Run "go mod tidy" to add or update its dependencies.\n'
