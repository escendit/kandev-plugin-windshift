# Changelog

## [0.5.0] - 2026-11-30

### Changed

- feat: replace Import with a + Task preset menu that opens Kandev's create-task dialog (#30) (750d0f8)


## [0.4.0] - 2026-11-30

### Changed

- feat: richer Windshift item browser with header, search, filters, sort and item rows (#28) (5023162)
- feat: add a per-workspace Windshift enable toggle (#25) (d8ec2b2)


## [0.3.0] - 2026-11-30

### Changed

- feat: show Windshift status and priority colors in the item list and task panel (#13) (ef6cdbf)
- fix: inherited time projects, close retry and long parallel days (#12) (527ed57)
- fix: shorten imported task titles to Kandev's 60-character limit (#10) (21397d5)


## [0.2.0] - 2026-11-30

### Changed

- fix(ci): run UI tests with a glob so Node 24 finds them (0fb2b59)
- fix: serialize per-task work, scope links to their connection, panel workspace (a401a84)
- fix: bind the stored token to its URL and make manual booking safe to retry (783926e)
- review: keep task links inside the configured Windshift workspace (2138725)
- build: adopt template packaging, verification and CI for the Windshift plugin (0a9da77)
- feat: add workspace settings, task panel, and item browser UI (afc9efb)
- feat: declare Windshift plugin manifest (API v2, least-privilege capabilities) (16a83f9)
- feat: serve settings, lookup, link, import, close and book actions (a38cc54)
- feat: close linked items and book session time when a task completes (3221b2d)
- feat: store settings per workspace, tokens as secrets, task links and ledger (d125875)
- feat: add Windshift REST v2 client (eea0226)
- feat: plan per-day worklogs from agent work intervals (4dc0760)
- Initial commit (2d81a15)

