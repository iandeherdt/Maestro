# The settings of the itch.io upload. Change them by hand; the agent cannot.
# The game's page on itch.io, which players see: USER/GAME, from its address
# https://USER.itch.io/GAME. It gets a build only when you release one:
# `maestro itch release`, a pushed tag such as v1.2.0, or Run workflow on
# the Actions page. A merge to main is never uploaded. Empty: nothing is
# released.
ITCH_TARGET=
# The channel the build is uploaded to. A channel named html5 (or one with
# "web" or "html" in it) is the one to mark "played in the browser" on itch.io.
ITCH_CHANNEL=html5
# Where the build is made, relative to the repository. It is not committed.
ITCH_BUILD_DIR=Builds/itch
# The butler version that uploads (https://itchio.itch.io/butler).
BUTLER_VERSION=15.24.0
