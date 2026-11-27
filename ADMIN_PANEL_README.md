# Admin Panel Integration

The existing `admin-panel/index.html` is embedded into the Go service and mounted
at `/admin-panel/` (or `{APP_BASE_PATH}/admin-panel/` when a base path is configured).
The main dashboard receives a visible fixed **Admin Panel** link in its lower-right
corner. The panel is served from the same origin and defaults its API URL to the
active gateway base path; single-device deployments use the existing default
device session. For multi-device deployments, set the device ID in API & Settings.

The integrated panel is protected by the existing `APP_BASIC_AUTH` HTTP Basic
username/password authentication. Configure a strong credential in `src/.env`,
for example `APP_BASIC_AUTH=admin:replace-with-a-long-unique-password`, and use
HTTPS for remote access. If credentials are missing, the panel refuses access
and explains how to configure authentication. No passwords or session secrets
are placed in frontend JavaScript.

See `admin-panel/README.md` for supported features and WhatsApp capability limits.
