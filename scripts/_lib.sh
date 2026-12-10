# Shared helpers for the test scripts. Sourced, not run.

# ensure_binary: make sure ./powclock exists. Tries, in order: an existing
# ./powclock, building with Go, downloading the prebuilt test release with
# the GitHub CLI. Exits with instructions if none works.
ensure_binary() {
  [ -x ./powclock ] && return 0
  if command -v go >/dev/null 2>&1; then
    echo "building ./powclock with $(go version)"
    go build -o powclock ./cmd/powclock && return 0
  fi
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  arch=$(uname -m)
  case "$arch" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; esac
  asset="powclock-$os-$arch"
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
  2. download $asset from the repo's Releases page on GitHub, save it as
     ./powclock in the repo root, and run: chmod +x powclock
MSG
  exit 1
}
