#!/bin/sh
# Uploads the build in $ITCH_BUILD_DIR/$ITCH_CHANNEL to itch.io with butler.
# Needs BUTLER_API_KEY (https://itch.io/user/settings/api-keys) in the
# environment; it is read by butler only and never written to a file. An
# upload whose files did not change since the last one is skipped by itch.
# The version shown on itch.io is ITCH_VERSION, or the commit.
set -eu
cd "$(dirname "$0")/../.."
. conventions/itch/env.sh
itch_settings
if [ -z "$ITCH_TARGET" ]; then
    echo "conventions: ITCH_TARGET is empty in conventions/itch/settings.sh, so there is nowhere to upload to." >&2
    exit 1
fi
if [ -z "${BUTLER_API_KEY:-}" ]; then
    echo "conventions: BUTLER_API_KEY is not set. Make a key at https://itch.io/user/settings/api-keys." >&2
    exit 1
fi
if [ ! -f "$ITCH_OUT/index.html" ]; then
    echo "conventions: there is no build in $ITCH_OUT. Run sh conventions/itch/build.sh first." >&2
    exit 1
fi

# butler itself: the one on the PATH, or the pinned version from itch.io's
# own download server (broth), kept in a folder of its own.
BUTLER=$(command -v butler || true)
if [ -z "$BUTLER" ]; then
    case "$(uname -s)-$(uname -m)" in
        Linux-x86_64) channel=linux-amd64 ;;
        Darwin-*) channel=darwin-amd64 ;; # runs on Apple silicon with Rosetta
        *) echo "conventions: no butler for $(uname -s) $(uname -m); install it yourself (https://itchio.itch.io/butler)." >&2; exit 1 ;;
    esac
    dir=${BUTLER_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/maestro-butler/$BUTLER_VERSION}
    if [ ! -x "$dir/butler" ]; then
        mkdir -p "$dir"
        echo "== butler $BUTLER_VERSION =="
        curl -fsSL --proto '=https' --tlsv1.2 -o "$dir/butler.zip" \
            "https://broth.itch.zone/butler/$channel/$BUTLER_VERSION/archive/default"
        (cd "$dir" && unzip -oq butler.zip && rm -f butler.zip && chmod +x butler)
    fi
    BUTLER=$dir/butler
fi
"$BUTLER" version

version=${ITCH_VERSION:-$(git rev-parse --short=12 HEAD 2>/dev/null || date -u +%Y%m%d%H%M%S)}
echo "== upload to $ITCH_TARGET:$ITCH_CHANNEL, version $version =="
"$BUTLER" push --if-changed --userversion "$version" "$ITCH_OUT" "$ITCH_TARGET:$ITCH_CHANNEL"
echo "Uploaded. The page: https://$(echo "$ITCH_TARGET" | cut -d/ -f1).itch.io/$(echo "$ITCH_TARGET" | cut -d/ -f2)"
