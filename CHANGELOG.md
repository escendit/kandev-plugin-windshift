# Changelog

## [0.6.0] - 2026-12-07

### Changed

- fix: push release commits as the release app so main's checks are bypassed (#44) (f4657ac)
- feat: hide completed items in the item browser by default (#42) (ada913f)
- chore: bump plugin SDK to 0.7.0 and drop the workspace-toggle fallbacks (#39) (ac6870d)
- feat: on/off switch on the Windshift integration card, nav and panel follow the workspace toggle (#38) (a30ad91)
- chore(deps): update dependency @kdlbs/plugin-sdk to v0.6.0 (#15) (714871b)
- chore(deps): update actions/setup-node digest to 8fccf15 (#32) (3018b11)
- feat: map "Me" to each Kandev user's own Windshift user (#36) (25024be)
- feat: act as the windshift source-issue provider for Kandev (#35) (9d6f950)
- feat: enable the Agent turns time source with Kandev session turn timing (#33) (22fddee)
- feat: prefill repository and branch from Windshift SCM links (#31) (d452219)
- chore(deps): update softprops/action-gh-release action to v3 (#22) (c33164d)
- chore(deps): update dependency node to v26 (#21) (a3a20cd)
- chore(deps): update actions/setup-node action to v7 (#20) (537aa92)
- chore(deps): update actions/setup-go action to v7 (#19) (328805c)
- chore(deps): update actions/checkout action to v7 (#18) (e35d812)
- chore(deps): update actions/setup-node digest to 2499707 (#14) (4f12eed)
- chore(deps): update actions/checkout digest to d23441a (#11) (a682f28)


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

