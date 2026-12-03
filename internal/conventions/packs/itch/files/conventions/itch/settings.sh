# The settings of the itch.io upload. Change them by hand; the agent cannot.
# The game on itch.io: USER/GAME, from its address https://USER.itch.io/GAME.
# Empty: nothing is uploaded, CI only checks these settings.
ITCH_TARGET=
# The channel the build is uploaded to. A channel named html5 (or one with
# "web" or "html" in it) is the one to mark "played in the browser" on itch.io.
ITCH_CHANNEL=html5
# Where the build is made, relative to the repository. It is not committed.
ITCH_BUILD_DIR=Builds/itch
# The butler version that uploads (https://itchio.itch.io/butler).
BUTLER_VERSION=15.24.0
