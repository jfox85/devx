#!/usr/bin/env bash
# Reproducible local install of devx (CLI + optionally the macOS desktop app)
# from a clean, pushed commit.
#
#   scripts/install-local.sh            # CLI only, from origin/main
#   scripts/install-local.sh --app      # also rebuild and install DevX.app
#   scripts/install-local.sh --ref v1.2 # build a specific ref instead
#
# Guarantees:
# - Builds in a throwaway worktree at the exact commit, so local edits and
#   untracked files can never leak into an installed binary.
# - Refuses a ref that is not on the remote (no unpushed builds).
# - Stamps version/commit/date and verifies the installed binary reports
#   that commit.
# - Backs up what it replaces (devx.previous, DevX.app.previous) and restores
#   the app automatically if the swap fails.
# - With --app, signs DevX.app with DEVX_CODESIGN_IDENTITY, or else with the
#   identity of the installed app when that identity is in the keychain, so
#   macOS privacy grants survive rebuilds.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REF="origin/main"
WITH_APP=0
while [[ $# -gt 0 ]]; do
	case "$1" in
	--app) WITH_APP=1 ;;
	--ref)
		REF="$2"
		shift
		;;
	-h | --help)
		sed -n '2,20p' "$0"
		exit 0
		;;
	*)
		echo "unknown argument: $1" >&2
		exit 2
		;;
	esac
	shift
done

for tool in git go npm; do
	command -v "$tool" >/dev/null || {
		echo "missing required tool: $tool" >&2
		exit 1
	}
done

APP_DEST=/Applications/DevX.app

# Prints the SHA-1 of the certificate that signed the app at $1, if it is a
# valid code-signing identity in this keychain; prints nothing otherwise
# (ad-hoc signed, unsigned, or a certificate we can't sign with).
installed_app_identity() {
	local app="$1" tmp sha identities
	[[ -d "$app" ]] || return 0
	tmp="$(mktemp -d "${TMPDIR:-/tmp}/devx-cert.XXXXXX")"
	if codesign -d --extract-certificates="$tmp/c." "$app" >/dev/null 2>&1 && [[ -f "$tmp/c.0" ]]; then
		sha="$(shasum -a 1 "$tmp/c.0" | awk '{print toupper($1)}')"
		identities="$(security find-identity -v -p codesigning 2>/dev/null || true)"
		if [[ "$identities" == *"$sha"* ]]; then
			echo "$sha"
		fi
	fi
	rm -rf "$tmp"
}

if [[ "$WITH_APP" == 1 && -z "${DEVX_CODESIGN_IDENTITY:-}" ]]; then
	DEVX_CODESIGN_IDENTITY="$(installed_app_identity "$APP_DEST")"
	if [[ -n "$DEVX_CODESIGN_IDENTITY" ]]; then
		export DEVX_CODESIGN_IDENTITY
		echo "==> Signing DevX.app with the installed app's identity ($DEVX_CODESIGN_IDENTITY)"
	else
		echo "warning: DEVX_CODESIGN_IDENTITY is unset and the installed app's identity is unavailable;" >&2
		echo "         DevX.app will be ad-hoc signed and macOS may re-prompt for folder access" >&2
	fi
fi

cd "$ROOT"
git fetch -q origin
COMMIT="$(git rev-parse --verify "$REF^{commit}")"
if ! git branch -r --contains "$COMMIT" | grep -q .; then
	echo "refusing to build $REF ($COMMIT): it is not on any remote branch" >&2
	exit 1
fi
# version.Info.String prints the first 7 characters of GitCommit; use exactly
# that so the post-build check matches regardless of core.abbrev.
SHORT="${COMMIT:0:7}"

# `go install` uses GOBIN, else the first GOPATH entry's bin.
GOBIN_DIR="$(go env GOBIN)"
if [[ -z "$GOBIN_DIR" ]]; then
	GOPATH_FIRST="$(go env GOPATH)"
	GOPATH_FIRST="${GOPATH_FIRST%%:*}"
	GOBIN_DIR="$GOPATH_FIRST/bin"
fi
DEST="$GOBIN_DIR/devx"

WORK="$(mktemp -d "${TMPDIR:-/tmp}/devx-install.XXXXXX")"
cleanup() {
	git -C "$ROOT" worktree remove --force "$WORK/src" >/dev/null 2>&1 || true
	rm -rf "$WORK"
}
trap cleanup EXIT
git worktree add -q --detach "$WORK/src" "$COMMIT"
cd "$WORK/src"

# Only release tags (v*) published on the remote name a version; local scratch
# tags, even v-prefixed ones, must not leak into the version string.
VERSION="$("$ROOT/scripts/version.sh" "$COMMIT")"
BUILD_DATE="$(date -u '+%Y-%m-%d_%H:%M:%S')"
LDFLAGS="-X github.com/jfox85/devx/version.Version=$VERSION -X github.com/jfox85/devx/version.GitCommit=$SHORT -X github.com/jfox85/devx/version.BuildDate=$BUILD_DATE"

echo "==> Building devx $VERSION ($SHORT) from $REF"
# The SPA is embedded from web/dist, which is committed; rebuild it and fail
# if the committed bundle is stale, so the binary matches the source.
(cd web/app && npm ci --no-audit --no-fund >/dev/null && npm run build >/dev/null)
if ! git diff --quiet -- web/dist || [[ -n "$(git ls-files --others -- web/dist)" ]]; then
	echo "web/dist at $SHORT does not match web/app; refusing to install a mismatched bundle" >&2
	exit 1
fi
go build -trimpath -ldflags "$LDFLAGS" -o "$WORK/devx" .

reported="$("$WORK/devx" version)"
[[ "$reported" == *"($SHORT)"* ]] || {
	echo "built binary reports '$reported', expected commit $SHORT" >&2
	exit 1
}

mkdir -p "$GOBIN_DIR"
if [[ -f "$DEST" ]]; then
	# Copy then rename: never rewrite an existing Mach-O in place, since macOS
	# kills a binary whose bytes change under its cached code signature.
	cp -p "$DEST" "$DEST.previous.tmp"
	mv -f "$DEST.previous.tmp" "$DEST.previous"
	echo "    previous binary kept at $DEST.previous ($("$DEST" version 2>/dev/null || echo unknown))"
fi
install -m 0755 "$WORK/devx" "$DEST.new"
mv -f "$DEST.new" "$DEST"
echo "==> Installed $DEST: $("$DEST" version)"

if [[ "$WITH_APP" == 1 ]]; then
	echo "==> Building DevX.app"
	./desktop/build-macos-app.sh >/dev/null
	APP_SRC="$WORK/src/desktop/build/DevX.app"
	app_reported="$("$APP_SRC/Contents/MacOS/devx" version)"
	[[ "$app_reported" == *"($SHORT)"* ]] || {
		echo "bundled CLI reports '$app_reported', expected commit $SHORT" >&2
		exit 1
	}
	if [[ -n "${DEVX_CODESIGN_IDENTITY:-}" ]]; then
		codesign --verify --strict --deep "$APP_SRC"
	fi
	if pgrep -x devx-desktop >/dev/null; then
		echo "    DevX.app is running; quit it before installing" >&2
		exit 1
	fi
	# Serialize the swap: concurrent --app runs share the .new/.previous paths,
	# and an overlapping restore could otherwise delete the other run's app.
	# mkdir is atomic; macOS ships no flock(1).
	APP_LOCK="${TMPDIR:-/tmp}/devx-install-app.lock"
	if ! mkdir "$APP_LOCK" 2>/dev/null; then
		echo "    another install-local.sh --app is running (lock: $APP_LOCK); remove the lock if it is stale" >&2
		exit 1
	fi
	trap 'rm -rf "$APP_LOCK"; cleanup' EXIT
	# Stage next to the destination first so the swap is two renames on one
	# volume, then restore the previous app if anything after the swap fails.
	rm -rf "$APP_DEST.new"
	ditto "$APP_SRC" "$APP_DEST.new"
	rm -rf "$APP_DEST.previous"
	had_previous=0
	if [[ -d "$APP_DEST" ]]; then
		mv "$APP_DEST" "$APP_DEST.previous"
		had_previous=1
	fi
	swapped=0
	restore_app() {
		echo "    $1; restoring the previous DevX.app" >&2
		# Only remove an app this run put in place.
		if [[ "$swapped" == 1 ]]; then
			rm -rf "$APP_DEST"
		fi
		if [[ "$had_previous" == 1 && ! -e "$APP_DEST" ]]; then
			mv "$APP_DEST.previous" "$APP_DEST"
		fi
		rm -rf "$APP_DEST.new"
		exit 1
	}
	mv "$APP_DEST.new" "$APP_DEST" || restore_app "could not move the new app into place"
	swapped=1
	installed_reported="$("$APP_DEST/Contents/MacOS/devx" version 2>/dev/null || true)"
	[[ "$installed_reported" == *"($SHORT)"* ]] || restore_app "installed app reports '$installed_reported', expected commit $SHORT"
	if [[ -n "${DEVX_CODESIGN_IDENTITY:-}" ]]; then
		codesign --verify --strict --deep "$APP_DEST" || restore_app "installed app failed signature verification"
	fi
	echo "==> Installed $APP_DEST (bundled CLI: $installed_reported)"
	if [[ "$had_previous" == 1 ]]; then
		echo "    previous app kept at $APP_DEST.previous"
	fi
fi

on_path="$(command -v devx || true)"
if [[ "$on_path" != "$DEST" ]]; then
	echo "warning: 'devx' on PATH is $on_path, not $DEST" >&2
fi
echo "Restart any running 'devx web' to pick up the new binary."
