# Admin Panel Integration Notes

## Contents
- `admin-panel/index.html` is a responsive English-language administration dashboard.
- The dashboard can connect to the existing REST API for health checks and immediate text/image/video/file sends.
- Dashboard preferences, target lists, templates metadata, schedule drafts, and gallery metadata are stored in the browser local storage. Use **Export Config** for backup.
- This panel is intentionally separate from the Go service. It does not silently alter server environment variables or database records.

## Integrated dashboard access

The Admin Panel is now embedded into the Go service and is available at
`{APP_BASE_PATH}/admin-panel/` (or `/admin-panel/` when `APP_BASE_PATH` is empty).
The main dashboard displays a fixed **Admin Panel** link in its lower-right corner.
The link opens this existing panel on the same origin, so it uses the current
gateway URL and can use the same browser HTTP Basic Auth login.

For the integrated panel, configure a non-empty username and strong password in
`src/.env` before exposing the service, for example:

```env
APP_BASIC_AUTH=admin:replace-with-a-long-unique-password
```

The service's existing Basic Auth middleware protects both the main dashboard,
API routes, and integrated Admin Panel. The browser will prompt for the username
and password. If credentials are not configured, the integrated Admin Panel
returns a setup message rather than being exposed without authentication.
Use HTTPS whenever accessed over a network; HTTP Basic Auth does not encrypt
credentials without TLS.

When hosted standalone, open `admin-panel/index.html` in a modern browser or
host the `admin-panel` directory on a trusted HTTPS static host. In **API &
Settings**, enter the gateway base URL and device ID. Standalone hosting still
requires the API's configured CORS/origin rules and authenticated API access.

## Existing supported backend features found in this source
- Group join events and personalized welcome-card rendering already exist in `src/infrastructure/whatsapp/group_welcome.go`.
- Welcome behavior is configured by `GROUP_WELCOME_ENABLED`, `GROUP_WELCOME_CAPTION`, and `GROUP_WELCOME_GROUPS` in `src/.env.example`.
- Existing scheduled group messages are configured with `GROUP_SCHEDULED_MESSAGES_ENABLED`, `GROUP_SCHEDULED_MESSAGES_INTERVAL`, `GROUP_SCHEDULED_MESSAGES_GAP`, `GROUP_SCHEDULED_MESSAGES_FILE`, and `GROUP_SCHEDULED_MESSAGES_GROUPS`.
- REST send endpoints include `/send/message`, `/send/image`, `/send/video`, `/send/file`, and `/send/poll`. The dashboard uses the text/image/video/file endpoints. Poll submission requires the repository's poll request schema and is not wired to the generic text composer.
- Newsletter (WhatsApp Channel) REST routes include follow/unfollow/info/directory/messages/live-updates. Newsletter event handling forwards bot join/leave and newsletter message updates to webhooks.

## Important WhatsApp capability boundaries
The repository's newsletter events do not provide individual subscriber join events or a subscriber roster with profile photos. The WhatsApp API used by this project also does not expose a bot operation to change a group's wallpaper or a channel background for all users. Therefore:
- Group welcome cards are supported by the existing backend.
- Channel subscriber welcome cards and channel member profile synchronization are not implemented; the source API does not provide the required event/member data.
- Background assets can be stored/used in generated cards or posts, but cannot be pushed as WhatsApp app wallpaper/background settings.
- Profile showcase scheduling in the dashboard is a configuration draft only. It does not scrape member lists or send private messages. For a real opt-in spotlight workflow, collect member-submitted details and implement a backend queue that posts only to explicitly configured group JIDs.
- AI automation requires a separately configured AI provider and reviewed backend workflow. The panel stores workflow drafts; it does not pretend an AI agent is running.

## Configure existing group welcome behavior
Edit the service environment using the names in `src/.env.example`, for example:
```env
GROUP_WELCOME_ENABLED=true
GROUP_WELCOME_CAPTION=Welcome {mention} to {group}! — {bot}
GROUP_WELCOME_GROUPS=1203xxxxxxxxxxxx@g.us
```
Use actual group JIDs. Restart the Go service after changing environment variables. Do not expose credentials in frontend files.

## Security
- The integrated Admin Panel uses the server's existing `APP_BASIC_AUTH` username/password authentication; credentials remain server-side in `src/.env` and are not embedded in HTML/JavaScript.
- Serve the dashboard and Admin Panel over HTTPS and restrict them to trusted administrators.
- Keep API tokens out of exported configuration files and never commit secrets.
- Apply server-side upload size/type validation. Browser checks are convenience only.
- Use opt-in group broadcasts, platform-compliant rate limits, and admin approval for moderation actions.
