# Changes from Godwit

This is a modified copy of [Godwit](https://github.com/godwit-email/godwit)
(Apache-2.0), starting from version 1.49.0. It is not an official Godwit release.

- `mygo.config.ts`: the official update feed is removed, so an official update
  cannot replace this copy.
- `.github/workflows/`: the original project's workflows (publishing, store,
  website, CI) are kept in `.github/upstream-workflows/`, where they do not run.
  `build.yml` builds the Mac and Windows apps instead.
