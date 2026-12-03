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
itch_page() { # NAME VALUE
    case "$2" in
        "") ;;
        */*/*|/*|*/) echo "conventions: $1 must be USER/GAME, not '$2'." >&2; return 1 ;;
        */*)
            if ! printf '%s' "$2" | grep -Eq '^[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$'; then
                echo "conventions: $1 must be USER/GAME, letters, digits, - and _ only, not '$2'." >&2
                return 1
            fi ;;
        *) echo "conventions: $1 must be USER/GAME (from https://USER.itch.io/GAME), not '$2'." >&2; return 1 ;;
    esac
}

itch_settings() {
    ok=0
    itch_page ITCH_TARGET "$ITCH_TARGET" || ok=1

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

# ITCH_RELEASE, in the root of the repository, asks for a release: its first
# line is the version, such as 1.2.0. A pull request that changes it releases
# that version to itch.io once it is merged. The agent may write it when a
# ticket asks for a release; the owner's merge is what releases.
itch_release_version() {
    [ -f ITCH_RELEASE ] || return 0
    sed -n '/[^[:space:]]/{s/^[[:space:]]*//;s/[[:space:]]*$//;p;q;}' ITCH_RELEASE
}

itch_release_check() {
    [ -f ITCH_RELEASE ] || return 0
    v=$(itch_release_version)
    if ! printf '%s' "$v" | grep -Eq '^v?[0-9]+(\.[0-9]+){0,3}([.+-][A-Za-z0-9.]+)?$'; then
        echo "conventions: the first line of ITCH_RELEASE must be a version, such as 1.2.0, not '$v'." >&2
        return 1
    fi
}
