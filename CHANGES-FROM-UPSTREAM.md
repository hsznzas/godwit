# Changes from Godwit

This is a modified copy of [Godwit](https://github.com/godwit-email/godwit)
(Apache-2.0), starting from version 1.49.0. It is not an official Godwit release.

- `mygo.config.ts`: the official update feed is removed, so an official update
  cannot replace this copy.
- `.github/workflows/`: the original project's workflows (publishing, store,
  website, CI) are kept in `.github/upstream-workflows/`, where they do not run.
  `build.yml` builds the Mac and Windows apps instead.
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
