# Shared helpers for the test scripts. Sourced, not run.

# ensure_binary: make sure ./powclock exists and is current. Tries, in order:
# building with Go (always, when available), an existing ./powclock, the prebuilt binary on the 'binaries'
# branch, a GitHub release via the gh CLI. Exits with instructions if none works.
ensure_binary() {
  # With Go available, always rebuild: the dashboard is compiled into the
  # binary, so a stale ./powclock after `git pull` shows the old interface.
  # (Incremental builds take a second or two.)
  if command -v go >/dev/null 2>&1; then
    echo "building ./powclock with $(go version)"
    go build -o powclock ./cmd/powclock && return 0
  fi
  [ -x ./powclock ] && { echo "using existing ./powclock (no Go found; may be out of date)"; return 0; }
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  arch=$(uname -m)
  case "$arch" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; esac
  asset="powclock-$os-$arch"
  echo "fetching prebuilt $asset from the 'binaries' branch"
  if git fetch -q --depth 1 origin binaries 2>/dev/null &&
     git show "FETCH_HEAD:$asset" > powclock 2>/dev/null; then
    chmod +x powclock && return 0
  fi
  rm -f powclock
  if command -v gh >/dev/null 2>&1; then
    echo "downloading prebuilt $asset from the latest release (gh)"
    if gh release download --repo Vermont-Secure-Computing/decentralized-clock \
         --pattern "$asset" --output powclock --clobber 2>/dev/null; then
      chmod +x powclock && return 0
    fi
  fi
  cat >&2 <<MSG

Could not get a powclock binary. Either:
  1. install Go 1.21+  (macOS: brew install go   Debian/Ubuntu: sudo apt install golang-go
                        or https://go.dev/dl/), then re-run; or
  2. git fetch origin binaries && git show FETCH_HEAD:$asset > powclock && chmod +x powclock
MSG
  exit 1
}
