#!/usr/bin/env bash
# Installs aqua and the CLI tools pinned in aqua.yaml.
#
# Usage:
#   setup-aqua.sh                    install aqua, then run `aqua i`
#   setup-aqua.sh --update-checksum  install aqua, then regenerate aqua-checksums.json
#   setup-aqua.sh --path             print the directories to put first on PATH
#
# --update-checksum skips `aqua i`, which refuses a new tool version until
# aqua-checksums.json holds its checksum.
#
# aqua is installed with `go install`, so the Go checksum database verifies it.
# It goes into AQUA_ROOT_DIR/cli/<version>, not into the bin directory, where a
# user's own aqua may keep a link to another version. The tools in the bin
# directory are links to aqua-proxy, which runs the first aqua on PATH, so
# --path prints the aqua directory first.
#
# A marker file named after the aqua version and a hash of aqua.yaml and
# aqua-checksums.json records the last install, so a run with nothing changed
# needs neither Go nor the network.
#
# Checkouts of a user share AQUA_ROOT_DIR, and two concurrent `aqua i` runs can
# fail with ETXTBSY, so installs hold a lock.
set -euo pipefail

AQUA_VERSION=v2.66.1

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
AQUA_ROOT_DIR=${AQUA_ROOT_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/aquaproj-aqua}
AQUA_BIN_DIR=$AQUA_ROOT_DIR/bin
AQUA_CLI_DIR=$AQUA_ROOT_DIR/cli/$AQUA_VERSION

mode=${1:-}
case "$mode" in
--path)
    echo "$AQUA_CLI_DIR:$AQUA_BIN_DIR"
    exit 0
    ;;
"" | --update-checksum) ;;
*)
    echo "usage: $0 [--update-checksum | --path]" >&2
    exit 2
    ;;
esac

inputs_hash=$(cat "$REPO_ROOT/aqua.yaml" "$REPO_ROOT/aqua-checksums.json" | sha256sum | cut -c1-12)
marker=$AQUA_ROOT_DIR/.installed-$AQUA_VERSION-$inputs_hash
installed() {
    [ -z "$mode" ] && [ -e "$marker" ] && [ -x "$AQUA_CLI_DIR/aqua" ]
}
if installed; then
    exit 0
fi

# The kernel releases the lock when the holder exits, even when it is killed.
# flock(1) takes it on Linux; perl takes it on macOS, which has no flock(1).
mkdir -p "$AQUA_ROOT_DIR"
exec 9>"$AQUA_ROOT_DIR/.setup-lock"
if command -v flock >/dev/null; then
    flock 9
else
    perl -MFcntl=:flock -e 'open(my $fd, ">&=", 9) or die "$!"; flock($fd, LOCK_EX) or die "$!"'
fi

# Another run may have finished the install while this one waited.
if installed; then
    exit 0
fi

# aqua may need a newer Go than the toolchain in go.mod, and setup-go sets
# GOTOOLCHAIN=local. GOTOOLCHAIN=auto lets go download the toolchain aqua
# needs, which the Go checksum database also verifies. Running outside the
# repository keeps go.mod from choosing the toolchain.
if [ ! -x "$AQUA_CLI_DIR/aqua" ]; then
    (cd / && GOTOOLCHAIN=auto GOBIN=$AQUA_CLI_DIR GOFLAGS= go install "github.com/aquaproj/aqua/v2/cmd/aqua@$AQUA_VERSION")
fi

# aqua reads aqua.yaml from the working directory or its parents.
cd "$REPO_ROOT"
export PATH=$AQUA_CLI_DIR:$AQUA_BIN_DIR:$PATH

if [ "$mode" = --update-checksum ]; then
    aqua update-checksum -prune
    exit 0
fi

aqua i
touch "$marker"
