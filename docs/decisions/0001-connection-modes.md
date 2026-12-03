# 0001: Connection modes and whose Windshift credential acts

- Status: accepted
- Date: 2026-12-03
- Issue: [#27](https://github.com/escendit/kandev-plugin-windshift/issues/27)

## Context

Each Kandev workspace stored one Windshift API token, shared by every user of
the workspace. The item browser's **Me** filter became `assignee =
currentUser()`, the token owner. Every change the plugin made in Windshift was
attributed to that person too.

SDK 0.6.0 tells the backend who calls an action (`ActorID`), and lets it keep
plugin-owned secrets under any key. It cannot reveal the Kandev user's email,
so matching Windshift users by email is not possible.

## Decision

A workspace administrator chooses a **connection mode** (`auth_mode`):

1. `shared` (default, also for settings saved before modes existed): one
   workspace token. Each user may choose, in `host.storage`, the Windshift
   user **Me** stands for. The UI sends it as `me_user_id` together with the
   Windshift URL it was chosen for, and the server ignores a choice made for
   another URL. Without a choice, Me is the token owner and the filter says
   so. A client-supplied id grants nothing: any user may already filter by
   `user:<id>`.
2. `user_token`: each user's own Windshift API token.
3. `user_oauth`: each user's own Windshift OAuth sign-in (see
   [oauth-setup.md](../oauth-setup.md)). Authorization code with PKCE,
   through the public `oauth-callback` webhook with single-use, expiring
   state; refreshes are serialized per user because Windshift rotates
   refresh tokens and revokes the family on replay. Windshift issues OAuth
   tokens to a per-user agent (`currentUser()`, `/users/me` and userinfo all
   name the agent), so **Me** follows the user's choice as in `shared`, and
   Windshift attributes changes to the agent. We accepted this knowing it;
   per-user API tokens remain the way to act as the person.

Per-user credentials are plugin secrets keyed
`workspace.<id>.user.<sha256(actor)>.cred`, bound to the Windshift URL and
mode they were made for. They are never returned to a browser.

**Whose credential acts:**

- Interactive actions (browse, facets, link, draft, manual close and book)
  use the caller's own credential. There is no fallback to the service
  token; a user who has not connected gets `connect_required` (409), and the
  UI asks them to connect.
- Settings checks and pickers use the workspace token, else the admin's own
  credential.
- Background work (completion automation, Kandev source-issue calls) has no
  caller. It acts as the task owner, which is the user recorded as linking the
  task (`TaskLink.LinkedBy`), else the task's `CreatedBy`. If neither has
  connected, it uses the optional service token. Without that, nothing is
  written to Windshift and the task panel says why.

The facet cache is keyed per user in per-user modes, so one user's lookups are
never served to another.

## Consequences

- Shared workspaces behave as before, plus an optional per-user Me.
- In per-user modes Windshift attributes changes to the people who made them
  (to their OAuth agent with `user_oauth`). Visibility follows each user's
  Windshift permissions.
- A per-user workspace without a service token cannot be saved until the
  admin has connected their own account for its URL.
- `TaskLink.LinkedBy` is only recorded for links made after this change. Older
  links fall back to the task's creator.
