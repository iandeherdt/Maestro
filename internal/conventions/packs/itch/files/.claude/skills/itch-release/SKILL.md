---
name: itch-release
description: Use when a ticket asks to release, publish or ship the game to itch.io. A release is asked for by changing the file ITCH_RELEASE; the owner's merge is what releases.
---

# Releasing the game to itch.io

The game is uploaded to itch.io by CI, never from your workspace, and only
when a release is asked for. Merges to main are not uploaded on their own.

When a ticket asks for a release:

1. Choose the version. Read `ITCH_RELEASE` in the root of the repository if it
   is there: its first line is the last version released this way. Unless the
   ticket names a version, raise it: the last number for fixes (1.2.0 to
   1.2.1), the middle one for new features (1.2.1 to 1.3.0). With no file yet,
   start at 0.1.0.
2. Write `ITCH_RELEASE` with the version on the first line. Lines after it
   are notes for people: what is new in this version, a few short lines.
3. Run `sh conventions/itch/check.sh`; it checks the version.
4. Commit only that change unless the ticket asks for more, and say in the
   pull request that merging it releases version X to itch.io.

Do not change `conventions/itch/` (the settings, the scripts) or the
workflow: you cannot, and the release does not need it. Do not make tags.
If the game does not build or its tests fail, say so on the ticket instead
of asking for a release.
