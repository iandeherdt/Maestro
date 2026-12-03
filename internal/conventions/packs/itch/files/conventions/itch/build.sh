#!/bin/sh
# Builds the game for the browser (Unity's WebGL player) into
# $ITCH_BUILD_DIR/$ITCH_CHANNEL, ready for push.sh. The scenes are those of
# the build (File > Build Profiles, the scene list); the first one starts
# the game. Needs a Unity licence and the Editor's WebGL Build Support.
set -eu
cd "$(dirname "$0")/../.."
. conventions/itch/env.sh
itch_settings
. conventions/unity/env.sh

# The WebGL player is a module of the Editor: in the Docker image
# unityci/editor:*-webgl-*, or added with Unity Hub (Installs, Add modules,
# Web Build Support).
found=
for d in "$UNITY_DATA/PlaybackEngines/WebGLSupport" "$UNITY_EDITOR/Data/PlaybackEngines/WebGLSupport" \
    "$UNITY_DATA/../../PlaybackEngines/WebGLSupport"; do
    [ -d "$d" ] && found=$d && break
done
if [ -z "$found" ]; then
    echo "conventions: the Unity Editor in $UNITY_EDITOR has no WebGL Build Support." >&2
    echo "With Unity Hub: Installs, the project's version, Add modules, Web Build Support. In Docker: an unityci/editor image whose tag has 'webgl' in it." >&2
    exit 1
fi
licence

helper=Assets/MaestroItchBuild
if [ -e "$helper" ]; then
    echo "conventions: $helper already exists; it is reserved for the itch.io build." >&2
    exit 1
fi
rm -rf "$ITCH_OUT"
mkdir -p "$ITCH_OUT" "$helper/Editor"
cp conventions/itch/MaestroItchBuild.cs "$helper/Editor/MaestroItchBuild.cs"
log=$(mktemp)
tidy() { rm -rf "$helper" "$helper.meta" "$log"; }
trap tidy EXIT

ITCH_OUT_ABS=$(cd "$ITCH_OUT" && pwd)
export ITCH_OUT_ABS
echo "== WebGL build into $ITCH_OUT, in Unity =="
status=0
unity -buildTarget WebGL -executeMethod MaestroItchBuild.Run -logFile "$log" >/dev/null 2>&1 || status=$?
grep -E 'MaestroItchBuild:' "$log" | sed 's/^/unity: /' >&2 || true
if [ "$status" -ne 0 ] || [ ! -f "$ITCH_OUT/index.html" ]; then
    mkdir -p Logs && cp "$log" Logs/maestro-itch-build.log 2>/dev/null || true
    errors=$(grep -E ': error [A-Z]+[0-9]+|Scripts have compiler errors|Build Finished, Result: Failure|No valid Unity Editor license' "$log" | sort -u | head -n 40 || true)
    if [ -n "$errors" ]; then printf '%s\n' "$errors" >&2; else tail -n 40 "$log" >&2; fi
    echo "conventions: the WebGL build failed (exit $status). The whole log is Logs/maestro-itch-build.log." >&2
    exit 1
fi
echo "Built: $ITCH_OUT ($(du -sh "$ITCH_OUT" | cut -f1))."
