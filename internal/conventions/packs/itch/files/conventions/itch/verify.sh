#!/bin/sh
# Every check of this pack that decides whether a change is acceptable: the
# settings of the upload. Needs no network and no Unity. The Maestro service
# runs this before it pushes anything, and CI runs the same script. The
# build and the upload themselves run in CI on the main branch only.
set -eu
cd "$(dirname "$0")/../.."
. conventions/itch/env.sh
itch_settings
itch_release_check
for f in conventions/itch/build.sh conventions/itch/push.sh conventions/itch/MaestroItchBuild.cs conventions/unity/env.sh; do
    [ -f "$f" ] || { echo "conventions: $f is missing. Run \`maestro conventions apply unity itch\` again." >&2; exit 1; }
done
if [ -z "$ITCH_TARGET" ]; then
    echo "itch: no page to release to (ITCH_TARGET is empty in conventions/itch/settings.sh)."
else
    echo "itch: releases go to $ITCH_TARGET:$ITCH_CHANNEL; merges to main are not uploaded."
fi
if [ -f ITCH_RELEASE ]; then
    echo "itch: ITCH_RELEASE asks for version $(itch_release_version); a merge to main that changes it releases it."
fi
