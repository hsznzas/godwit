# 0073: Calendars, read only, with a sign-in of their own

## Context

The user wants to see the events of all their accounts together, or of one, in
Godwit. The accounts are Gmail and Outlook ones, whose mail sign-ins do not
reach a calendar.

## Decision

- **One more sign-in per account.** A calendar is turned on for an account in
  the calendar's sidebar or the account's settings, with an OAuth grant for
  calendars alone. The mail sign-in is not widened: refusing the calendar costs
  no mail. The grant must be the account's own address (`ErrWrongAccount`).
- **Google over CalDAV, Microsoft over Graph.** Google's CalDAV takes only the
  `calendar` scope, so its page says Godwit may change calendars; Godwit sends
  no request that writes. Microsoft's is `Calendars.Read`.
- **A cache, not a store.** `calendar_events` holds the occurrences from three
  months back to a year ahead, read again every 15 minutes, a calendar whose
  version did not change once a day. A failed read keeps what the last one
  found; an empty list of calendars counts as a failure.
- **For the interface alone.** Every method is `uiOnly`: no program, plugin or
  model reads events, and `calendars.changed` is not journaled.
- **Per computer.** Account sync (ADR 0072) does not carry calendar sign-ins.

## Consequences

Turning a calendar off, or removing its account, deletes its events and
sign-in from this computer. iCloud and other CalDAV servers, and changing or
answering events, are not covered.
