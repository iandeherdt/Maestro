# Shared by the scripts next to it. Not a rule by itself.
# A target or channel set outside wins, so one upload can go elsewhere by
# hand: ITCH_TARGET=me/test-game sh conventions/itch/publish.sh
itch_target_env=${ITCH_TARGET:-}
itch_channel_env=${ITCH_CHANNEL:-}
. conventions/itch/settings.sh
ITCH_TARGET=${itch_target_env:-$ITCH_TARGET}
ITCH_CHANNEL=${itch_channel_env:-$ITCH_CHANNEL}
ITCH_OUT=$ITCH_BUILD_DIR/$ITCH_CHANNEL

# Fails with words when a setting is not one this pack can use.
itch_settings() {
    ok=0
    case "$ITCH_TARGET" in
        "") ;;
        */*/*|/*|*/) echo "conventions: ITCH_TARGET must be USER/GAME, not '$ITCH_TARGET'." >&2; ok=1 ;;
        */*)
            if ! printf '%s' "$ITCH_TARGET" | grep -Eq '^[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$'; then
                echo "conventions: ITCH_TARGET must be USER/GAME, letters, digits, - and _ only, not '$ITCH_TARGET'." >&2
                ok=1
            fi ;;
        *) echo "conventions: ITCH_TARGET must be USER/GAME (from https://USER.itch.io/GAME), not '$ITCH_TARGET'." >&2; ok=1 ;;
    esac
    if ! printf '%s' "$ITCH_CHANNEL" | grep -Eq '^[a-z0-9][a-z0-9_-]{0,63}$'; then
        echo "conventions: ITCH_CHANNEL must be one word of lowercase letters, digits, - and _, such as html5, not '$ITCH_CHANNEL'." >&2
        ok=1
    fi
    case "$ITCH_BUILD_DIR" in
        ""|/*|*..*) echo "conventions: ITCH_BUILD_DIR must be a folder inside the repository, such as Builds/itch, not '$ITCH_BUILD_DIR'." >&2; ok=1 ;;
    esac
    if ! printf '%s' "$BUTLER_VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
        echo "conventions: BUTLER_VERSION must be a version such as 15.24.0, not '$BUTLER_VERSION'." >&2
        ok=1
    fi
    return "$ok"
}
