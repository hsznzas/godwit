# 0074: Updates from this copy's own releases, in one click

## Context

This copy had no update feed: the official one would replace it with the
original Godwit. An installed copy could only be replaced by hand.

## Decision

- **Feed.** `updates` in `mygo.config.ts` names this repository's GitHub releases
  and the public half of a key of its own. An installed app takes only an update
  that key signed, whoever publishes it.
- **The key stays off GitHub.** Releases are built on the maintainer's Mac by
  `scripts/release.sh`, which leaves a draft to look at; `build.yml` only checks
  that the apps build, and no tag makes a release. Losing the key strands every
  installed copy, so it is kept in a password manager too.
- **One card, one click.** The app asks the feed a minute after launch and every
  six hours (Settings, Network privacy, turns it off) and offers a newer version
  in the sidebar, with one system notification when the window is not in front.
  The click downloads, verifies, installs and relaunches. The updater's own window
  stays for Check for Updates, and no longer checks in the background.
- **A failed start goes back.** mygo keeps the version before until the new one
  has shown its window, and puts it back otherwise.

## Consequences

Copies installed before 1.50.0 have no feed or key: they need one more install by
hand. Only Macs with Apple silicon get updates: no signed Windows archive is made.
The apps are signed ad hoc, so macOS warns at the first install from a download.
