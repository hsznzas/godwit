# Changes from Godwit

This is a modified copy of [Godwit](https://github.com/godwit-email/godwit)
(Apache-2.0), starting from version 1.49.0. It is not an official Godwit release.

- Updates come from this copy's own GitHub releases, signed with its own key, so
  an official update cannot replace it. One click in the sidebar installs one and
  relaunches. See `docs/adr/0074-updates-from-this-copy.md`.
- `.github/workflows/`: the original project's workflows (publishing, store,
  website, CI) are kept in `.github/upstream-workflows/`, where they do not run.
  `build.yml` builds the Mac and Windows apps instead, and
  `scripts/release.sh` makes a release.
- Account sync: every account and its sign-in can be kept, encrypted, in one
  account's own mailbox, so another device gets them with a recovery code. Off
  by default. See `docs/adr/0072-account-sync-in-the-main-mailbox.md`.
- A calmer inbox: list rows have a sender and a subject column and say how long
  ago mail came; newsletters and automatic notices take one faded line; archive,
  delete and quiet buttons show on hover; All Inboxes names each row's account, and
  Settings chooses which accounts it gathers.
- Mail about a payment is never a quiet row and is never deleted by AI, by
  programs or by a cleanup list; it can be archived.
- Quoted text folds by default, and more of it: replies from Outlook on the web
  and mobile, Arabic leads, and quotes with a signature or footer after them.
- Mail Google signs for a company's Workspace that has no DKIM key of its own is
  not called fraud, and the user can trust a sender or a whole domain for all
  its mail (`docs/sender-security.md`).
- A Calendar tab reads the calendars of Gmail and Outlook accounts, all together or
  one account's, and never changes them. See `docs/adr/0073-calendars.md`.
- Labels on list rows are icons beside the account's name; a conversation with a
  draft has an orange mark, and New Drafts filters the inbox by it.
- On IMAP accounts, Sent and Drafts are watched beside the inbox, so what
  another app sends or drafts shows within seconds; drafts on the server are
  read ahead and open at once, and stand with Godwit's own in one list.
