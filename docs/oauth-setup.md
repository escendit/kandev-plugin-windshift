# Set up Windshift sign-in (OAuth)

With **Each user signs in to Windshift (OAuth)**, every Kandev user connects
their own Windshift account once, with no tokens to copy. This guide is for:

1. a **Windshift administrator**, who registers Kandev as an OAuth client;
2. a **Kandev administrator**, who enters that client in the plugin;
3. **each user**, who connects.

## What to expect

Windshift does not issue an OAuth token to the person directly. It issues it
to a per-user **agent**, a Windshift user that belongs to the person and
always has the person's permissions. As a result:

- Each user sees in Windshift exactly what they can see themselves.
- Comments, status changes and worklogs made through Kandev show as the
  person's agent (for example "Ada's Kandev agent"), not the person.
- **Me** in the item browser would be the agent. Each user chooses their own
  Windshift user once under **Your Windshift connection** (this needs the
  `users:read` scope, which the plugin requests). Until then the filter says
  "Me (OAuth agent: …)".

If changes have to show under the person's own name, use **Each user's own
API token** instead.

## 1. Windshift administrator: register Kandev

1. In Kandev, open **Settings > Integrations > Windshift**. Under
   **Connection**, choose **Each user signs in to Windshift (OAuth)** and copy
   the **Redirect address**. It looks like
   `https://kandev.example.com/api/plugins/kandev-plugin-windshift/webhooks/oauth-callback`.
2. In Windshift, open **Settings > OAuth clients** and create a client:
   - **Name**: `Kandev`
   - **Redirect URIs**: the address from step 1, exactly
   - **Allowed scopes**: `items:read`, `items:write`, `workspaces:read`,
     `time:read`, `time:write`, `users:read`
   - Keep it enabled.
3. Copy the **client id** and **client secret**. Windshift shows the secret
   once.

## 2. Kandev administrator: enter the client

In **Settings > Integrations > Windshift > Connection**:

1. **Connection mode**: **Each user signs in to Windshift (OAuth)**.
2. **Windshift URL** and **Windshift workspace** as usual.
3. **OAuth client id** and **OAuth client secret** from step 1. The secret is
   stored encrypted for this workspace only and never shown again; leave the
   field empty later to keep it.
4. **Service token (optional)**: a Windshift API token. It is needed for the
   first save, to check the connection and load the workspace list. It is
   also used for automatic close and booking when a task's owner has not
   connected. After you have connected your own account (step 3), you can
   tick **Remove the stored service token** and save. The settings are then
   checked with your own sign-in.
5. **Save**.

## 3. Each user: connect

1. Open **Settings > Integrations > Windshift > Your Windshift connection**.
2. Click **Connect Windshift**. A new tab opens Windshift's consent page; sign
   in if needed and allow access.
3. The tab says "Your Windshift account is connected". Close it, return to
   Kandev and click **I have signed in** (or just switch back to the tab).
4. Choose **Your Windshift user**, so **Me** shows your items.

**Disconnect my account** forgets your tokens in Kandev. To revoke Kandev's
access in Windshift as well, remove the agent or its OAuth access in
Windshift.

## How it works

- **Connect Windshift** starts an authorization-code sign-in with PKCE (S256).
  The `state` names the Kandev workspace plus a random value that Kandev
  stores only hashed. It expires after 10 minutes and works once.
- Windshift redirects the browser to the plugin's public `oauth-callback`
  address. The plugin accepts only `GET` with a known state, exchanges the
  code at `/api/oauth/token` with the client secret and the PKCE verifier, and
  keeps the tokens as that user's own encrypted credential. The page it shows
  echoes nothing from the request.
- Access tokens last an hour. Kandev refreshes them shortly before they
  expire, one refresh per user at a time: Windshift rotates refresh tokens and
  revokes all of them when one is used twice. Refresh tokens last 30 days.
  When Windshift refuses a refresh, Kandev forgets the credential and asks the
  user to connect again.

## Troubleshooting

| What you see | Why | Fix |
|---|---|---|
| Windshift: "redirect_uri does not match a registered URI" | The client's redirect URI differs from Kandev's **Redirect address** (scheme, host, port or path) | Copy the address again from Kandev into the Windshift client |
| "This sign-in link expired or was already used" | More than 10 minutes passed, or the tab was reloaded | Click **Connect Windshift** again |
| "Windshift did not grant access" | **Deny** was clicked on the consent page | Connect again and allow access |
| "The Windshift sign-in settings changed" | The URL, mode or redirect address changed while signing in | Connect again |
| "Windshift sign-in is not set up yet" | The client id, secret or redirect address is missing | A Kandev administrator finishes step 2 |
| "Windshift did not accept Kandev's OAuth client" | The client id or secret in Kandev is wrong, for example after the secret was rotated in Windshift | A Kandev administrator enters the current secret; users stay connected and need not connect again |
| Asked to connect again after a while | The refresh token expired (30 days unused) or was revoked | Connect again |
| "Windshift rejected the API token (HTTP 403)" | The OAuth client lacks a scope | Add the scopes from step 1 to the client, then connect again |
| Kandev is reached through a different address than the one saved | The redirect address is saved when the settings are saved | Open the settings through the address users use, save again, and update the Windshift client |
