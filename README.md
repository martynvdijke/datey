# Datey — Important Date Reminder

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat&logo=go" alt="Go">
  <img src="https://img.shields.io/badge/SQLite3-003B57?style=flat&logo=sqlite" alt="SQLite">
  <img src="https://img.shields.io/badge/license-MIT-blue" alt="License">
  <img src="https://img.shields.io/badge/docker-ready-2496ED?style=flat&logo=docker" alt="Docker">
</p>

A self-hosted web application for tracking important dates and receiving automated reminders. Never miss a birthday, anniversary, or holiday again.

## Features

- **📅 Event Tracking** — Manage people and their important events (birthdays, anniversaries, weddings, holidays, meetings, custom) with dates and descriptions.
- **📥 ICS Import** — Preview and import events from `.ics` calendar files (all-day and timed events, yearly recurrences; duplicates skipped).
- **🔄 Live ICS Subscriptions** — Admins register remote ICS feed URLs; Datey polls them on a schedule (`SUBSCRIPTION_POLL_HOURS`) and diffs by UID, creating, updating and removing subscription-owned events while never touching manual events. Failed fetches keep the last good state and are shown under Settings → Calendar subscriptions.
- **🔄 Recurring Rules** — Built-in recurring events (Mother's Day 2nd Sunday of May, Father's Day 3rd Sunday of June, New Year's Day, Easter-based holidays) plus custom nth-weekday-of-month rules (e.g. "Last Monday of August"); ordinal 5 means "Last" and nonexistent ordinals skip the year.
- **⏰ Daily Scheduler** — Checks for upcoming events daily at a configurable hour and sends reminders. If the server was offline when a reminder was due, it catches up on the next startup: dates that fell inside the reminder window during the downtime are re-checked and sent with "was N days ago" phrasing (no duplicate sends).
- **📧 Email Notifications** — SMTP-based email reminders for upcoming events.
- **🔔 Gotify Notifications** — Push notifications via Gotify self-hosted server.
- **🤖 Telegram Notifications** — Reminders sent via Telegram bot.
- **🔔 ntfy Notifications** — Push notifications via ntfy.sh (or any self-hosted ntfy server), with optional bearer-token auth and priority levels.
- **🔗 Webhook Notifications** — Generic JSON-POST webhooks for any endpoint (Slack, Discord, IFTTT, custom scripts), with optional HMAC-SHA256 request signing.
- **🔧 Multi-Notification Registry** — Configure one or multiple channels; each is tested independently.
- **✅ Test Notifications** — Send test messages per channel from the settings page.
- **📊 Dashboard** — At-a-glance view of upcoming events with days remaining.
- **📈 Stats Dashboard** — Read-only `/stats` overview with age distribution, busiest birthday months, events-per-month histogram, upcoming milestones (next 60 days), and recently-missed events (last 30 days); CSS-only bar charts.
- **🗓️ Calendar View** — Full month calendar with upcoming events, theme-aware, with `<noscript>` fallback.
- **📅 Date Variant** — User-facing dates render day-first by default (`25 Dec`); switch to month-first (`Dec 25`) from Settings → Configuration (`DATE_VARIANT`). Existing installs render day-first after upgrade — change it back in Settings if you prefer US style. Machine feeds (iCal, RSS, APIs) always stay ISO 8601.
- **👥 Groups** — Organize people into one or more groups as searchable categories. Group detail pages hold members, their own events, and a shared notes timeline; filter the people list with the group dropdown or a `group:Family` search prefix.
- **👨‍👩‍👧 Relationships** — Typed links between people (`partner`, `parent`/`child`, `sibling`, `custom` with optional free-text label overriding the type name). Stored canonically directed (`parent` always parent→child) with read-time inverse derivation; symmetric types share a single row. Guards reject self-links and impossible mutual parent loops.
- **🏷️ Tags** — Lightweight free-form labels (e.g. `vip`, `summer-camp`) distinct from groups. Add/remove tags on a person's detail page with autocomplete (`GET /api/tags?q=`) and filter the people list via `?tag=vip` (comma-separated `?tag=a,b` is AND). Normalization is trim + lowercase, `^[a-z0-9_-]{1,30}$`, with deduplication. Tags render as `bg-info-subtle` chips, groups as `bg-secondary` badges.
- **🎁 Gift Ideas** — Track per-person gift ideas with title, optional notes/price/URL and status lifecycle (`idea`→`purchased`→`given`, any→`archived`). Add ideas from the person detail page and hide purchased/given/archived behind a spoiler-safe toggle (`?show_purchased=1`); deleting the person cascades to its ideas.
- **🖼️ Immich Profile Pictures** — One-click "Sync with Immich" bulk import from Settings matches every person by name (or per-person override) and imports their thumbnail locally. Uploaded photos always win over imported ones, removing a photo reverts to the live Immich proxy, and nothing is imported automatically when a person is created.
- **👤 User Management** — Multi-user support with admin and user roles.
- **📝 In-App Logging** — Ring-buffer log viewer filterable by level and source, with live log level changes.
- **🔍 People Search** — Quick search through people by name.
- **📇 vCard Import/Export** — Import one or more vCard files (with optional overwrite of existing people) and export contacts as vCard. `BDAY` supports full dates (`19951120`, `1995-11-20`) and year-less formats (`--0608`, `--06-08`, `-0608`, `0608`); year-less birthdays import as regular birthday events and are shown without an age.
- **🔁 CardDAV Sync** — Two-way, authenticated sync of people and birthdays with a CardDAV address book (Nextcloud, Baikal, iCloud, ...). Remote changes are pulled once a day (plus a manual "Sync Now" from Settings → Notifications); local edits are tracked and pushed back. `BDAY` becomes a birthday event and `NOTE` maps to notes. Conflicts resolve last-write-wins by `REV`/modification time; a server-side deletion either unlinks the local person (default, `keep`) or removes them (`delete`). Disabled until you enable it.
- **👥 Google Contacts Sync** — Pull-only (v1) sync of people, birthdays and notes from Google Contacts via the People API (`people.connections.list`) with OAuth2. Daily auto-sync plus manual "Sync Now" from Settings → Notifications.
- **🎂 Age Display** — Ages derived from birthday events, shown on the people list, person detail, and dashboard (leap-day aware).
- **🎖️ Milestone Badges** — Birthdays at 10, 18, 20, 21, 30–100 (decade) and anniversaries at 10, 25 (Silver), 50 (Golden), 60 (Diamond) show a milestone badge in the dashboard, calendar, and person detail views, plus a "milestones this year" summary on the dashboard. Yearless events show no badge. Optional 10 000-day badges are available flag-gated.
- **🎈 Annual Notifications** — Birthdays, anniversaries, weddings and holidays fire every year on their occurrence date, even when the stored date is historical (leap-day aware). Birthday reminders are on by default per person and can be turned off with the toggle on a person's detail page. On upgrade, existing people with a parseable `BDAY` in their stored vCard data get a birthday event backfilled once.
- **🌙 Lunar Calendar Birthdays** — Per-event calendar system (`gregorian` default | `lunar`) with per-year Chinese lunisolar conversion (via [6tail/lunar-go](https://github.com/6tail/lunar-go), MIT). Lunar month/day maps to a different Gregorian date each year; leap-month-marked entries resolve only in years containing that leap month (else no occurrence), regular entries always use the regular month. UI shows converted Gregorian date primary with lunar notation secondary (e.g. `Mar 4 · lunar 1/15`); feeds (iCal/RSS/upcoming JSON) emit Gregorian only. Supported year range ~1900–2100. Age for lunar birthdays counts completed lunar years (one per anniversary of the stored lunar month/day).
- **💾 Database Backup** — Automatic nightly SQLite backups plus a weekly backup on a configurable weekday, with on-demand backup and configurable retention.
- **♻️ Database Restore** — Validated, confirmation-guarded restore from any backup file in `BACKUP_DIR` or an uploaded `.db` file. Candidate is checked for SQLite header and `PRAGMA integrity_check`, staged as `restore-pending.db` with sentinel, and swapped at next restart. Download current database as safety copy before restoring; restore replaces ALL data.
- **🎨 Theme Selector** — Light, Dark, and E-Ink themes via an accessible select control.
 - **🖥️ TRMNL E-Ink Plugin** — `trmnl/` plugin folder plus per-device-token-protected `/api/trmnl/stats` and `/api/trmnl/birthdays` feeds to display upcoming dates and stats on a TRMNL e-ink display. Create one API token per display in Settings → API Tokens; rotate/revoke it without affecting other devices.
 - **📡 RSS Feed** — Public, key-protected RSS 2.0 feed of upcoming events (`/rss.xml`) for feed readers and aggregators.
 - **🔌 Upcoming Events API** — Public, key-protected JSON API (`/api/upcoming`) for scripts, dashboards and automations.
  - **🏠 Home Assistant Plugin** — `homeassistant/` plugin folder with key-protected `/api/homeassistant/stats` (RESTful sensor) and `/api/homeassistant/calendar` (calendar entity, all-day `start.date`/`end.date`) feeds plus `sensor.yaml`/`calendar.yaml` snippets for Home Assistant dashboards.
- **📲 PWA Offline Support** — installable Progressive Web App (`/manifest.json`, `/sw.js` caches the app shell and shows a generic offline page when offline; versioned cache busts on deploy). Add to Home Screen from your browser menu and enjoy instant loads.
- **🔔 Web Push Notifications** — browser push notifications via VAPID + service worker (`/sw.js`); enabled from Settings → Configuration, requires HTTPS (or localhost).
- **📡 Real-Time Notifications** — an SSE stream (`/events/stream`) pushes new-item alerts to open browser tabs the moment somebody adds a person or event, rendered as a toast plus a native browser notification when the tab is in the background.
- **📲 Android Push (FCM)** — the Flutter app registers its Firebase Cloud Messaging token via `POST /api/v1/devices` and receives a notification whenever another user adds a person or event. Configure `FCM_ENABLED`, `FCM_PROJECT_ID` and a `FCM_SERVICE_ACCOUNT_JSON` under Settings → Configuration; setup guide in [docs/android-push.md](docs/android-push.md).
- **♿ Accessibility** — Skip-to-content link, keyboard-operable controls, ARIA labels, focus management on HTMX swaps.
 - **🔑 API Tokens** — Bearer-token authentication for scripts and automations (`Authorization: Bearer ...`). Create, rotate, and revoke personal tokens from Settings → API Tokens; secrets are shown once and stored only as SHA-256 hashes.
- **📜 Audit Log** — Append-only, retention-capped record of security-relevant mutations (login success/failure, user create/delete, config saves, person/event/group deletes, backup run/restore, feed-key regeneration) with admin-only filterable viewer at `/settings/audit`. Retention via `AUDIT_RETENTION_MAX` (default 10000, min 100).
- **⚖️ Public legal & account deletion** — `/privacy`, `/terms` and `/account/delete` render from deployment config (no invented operator or processors). The privacy policy covers GDPR categories, legal bases, processors/transfers, retention, rights (including supervisory-authority complaints), security and children. Signed-in members delete their account from the deletion page, Settings → Delete account in the Android app, or `DELETE /api/v1/me`; the page also gives signed-out visitors a prefilled deletion-request email or operator instructions. Sessions, tokens, push subscriptions and notification channels are revoked in one transaction, and deleted usernames are pseudonymised in the audit log.
- **📦 Data portability** — `GET /api/v1/me/export` returns the account data that can be attributed to one person with `no-store` headers and no secrets. The web Settings page links it, and the Android app exposes Settings → Download my data with a JSON copy action. See [docs/legal.md](docs/legal.md).
- **🎭 Public demo account** — Optional, off by default except on `datey.vandijke.xyz`, provisioned idempotently at boot from `DEMO_USER_*`. It is a normal non-admin user and seeds a fictional address book only when the shared people table is empty. The web login page and Android onboarding show a **Try the demo account** button using the credentials advertised by `GET /api/auth/config`. Only enable it on a disposable deployment. See [docs/legal.md](docs/legal.md) and [docs/play-store.md](docs/play-store.md).
- **🔒 Security Hardening** — CSRF double-submit tokens on all state-changing requests, login rate limiting, sanitized error messages, SRI on CDN assets. One-time password-reset links are emailed via the configured email channel (see `APP_URL`); reset requests are rate-limited per IP and responses never reveal whether a username exists.
- **📈 Umami Analytics** — Optional analytics integration via Umami.
- **🔭 OpenTelemetry Support** — Optional OTLP export of traces, metrics, and logs (gRPC or HTTP/protobuf). HTTP and database spans carry trace context from incoming `traceparent` headers, and log records emitted with a context are correlated to the active span.
- **🐳 Docker Ready** — Multi-stage Docker build with health check and docker-compose support.
- **⚡ HTMX-Powered UI** — Fast, dynamic interface without heavy JavaScript frameworks.

## Quick Start

### Docker (Recommended)

```bash
docker compose up -d
```

Open **[http://localhost:6270](http://localhost:6270)** in your browser.

### Manual Setup

```bash
# Install dependencies
go mod download

# Build (FTS5 tag required for SQLite full-text search)
CGO_ENABLED=1 go build -tags fts5 -o datey .

# Run
./datey
```

## Configuration

Configuration is read from environment variables at startup. Every setting (except `DATA_DIR`) can additionally be overridden from the database by an administrator through the **Settings → Configuration** UI; database values take precedence over environment variables.

- **Database override** — Admin-saved values are persisted in the `app_config` SQLite table (singleton row, `NULL` = fall back to the env value).
- **Hot-reload** — Most fields (notifications, `REMINDER_DAYS`, `LOG_LEVEL`, `UMAMI_*`, `BACKUP_*`, etc.) take effect immediately after saving.
- **Restart required** — `PORT`, `SCHEDULER_HOUR`, `LOG_BUFFER_SIZE`, and `OTEL_ENDPOINT` are persisted but only applied on the next boot.
- **Data directory** — `DATA_DIR` is env-only and shown read-only in the admin UI, because the SQLite database is already open at that path before overrides load.

See `.env.example` for a template.

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `6270` | HTTP listen port *(restart required)* |
| `DATA_DIR` | `/data` | Data directory for SQLite database *(env-only, not DB-overridable)* |
| `SCHEDULER_HOUR` | `8` | Hour of day to run reminder check (**enforced**: 0–23) *(restart required)* |
| `REMINDER_DAYS` | `7` | Days ahead to look for upcoming events (**enforced**: 1–365) |
| `SCHEDULER_CATCHUP` | `true` | On startup, catch up reminders missed while the server was offline (**enforced**: boolean) |
| `SUBSCRIPTION_POLL_HOURS` | `24` | Hours between automatic ICS subscription fetches; `0` disables polling (**enforced**: 0–168) *(restart required)* |
| `DATE_VARIANT` | `european` | Date display variant for user-facing pages (**enforced**: `european` = day-first "25 Dec", `us` = month-first "Dec 25") |
| `LOG_LEVEL` | `warn` | Log level (**enforced**: must be one of `debug`, `info`, `warn`, `error`) |
| `LOG_BUFFER_SIZE` | `10000` | In-memory ring buffer size for log viewer *(restart required)* |
| `BACKUP_DIR` | — | Directory for database backups |
| `BACKUP_RETENTION_DAYS` | `30` | Days to retain daily backups before pruning |
| `WEEKLY_BACKUP_DAY` | `0` | Weekday for weekly backup (0=Sunday, 6=Saturday) |
| `WEEKLY_BACKUP_RETENTION_WEEKS` | `52` | Weeks to retain weekly backups |
| `OTEL_ENDPOINT` | — | OpenTelemetry OTLP endpoint for traces, metrics, and logs, e.g. `http://localhost:4317`. Unset disables telemetry *(restart required)* |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | — | Standard OTel endpoint; when set it takes precedence over `OTEL_ENDPOINT` *(env-only)* |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `grpc` | OTLP transport: `grpc` or `http/protobuf` *(env-only)* |
| `OTEL_SERVICE_NAME` | `datey` | Service name reported on traces, metrics, and logs *(env-only)* |
| `OTEL_TRACES_SAMPLER` | `parentbased_always_on` | Trace sampler: `always_on`, `always_off`, `traceidratio`, or `parentbased_*` (ratio via `OTEL_TRACES_SAMPLER_ARG`) *(env-only)* |
| `OTEL_RESOURCE_ATTRIBUTES` | — | Extra OTel resource attributes as `key=value` pairs *(env-only)* |
| `APP_URL` | — | Public base URL of this instance (e.g. `https://datey.example.com`); used to build password-reset links sent by email. When unset, reset links are derived from the incoming request instead (**enforced**: absolute URL) |
| `SMTP_HOST` | — | SMTP server hostname |
| `SMTP_PORT` | `587` | SMTP server port (**enforced**: 1–65535) |
| `SMTP_USER` | — | SMTP authentication username |
| `SMTP_PASS` | — | SMTP authentication password |
| `SMTP_TLS` | `true` | Enable TLS for SMTP |
| `SMTP_TIMEOUT` | `10` | SMTP timeout in seconds |
| `NOTIFICATION_EMAIL` | — | Email address to receive notifications |
| `GOTIFY_URL` | — | Gotify server URL |
| `GOTIFY_TOKEN` | — | Gotify application token |
| `TELEGRAM_BOT_TOKEN` | — | Telegram bot token |
| `TELEGRAM_CHAT_ID` | — | Telegram chat ID |
| `TELEGRAM_WEBHOOK_SECRET` | — | Secret required in Telegram's `X-Telegram-Bot-Api-Secret-Token` header to authenticate inbound bot updates (set the same value as `secret_token` in `setWebhook`) |
| `WEBHOOK_URL` | — | Comma-separated list of URLs that receive a JSON POST per reminder (required to enable webhook) |
| `WEBHOOK_SECRET` | — | Optional secret used to sign webhook requests (`X-Datey-Signature: sha256=<hmac>`) |
| `DISCORD_WEBHOOK_URL` | — | Discord channel webhook URL (**enforced**: absolute URL) |
| `SLACK_WEBHOOK_URL` | — | Slack incoming webhook URL (**enforced**: absolute URL) |
| `MATRIX_HOMESERVER_URL` | — | Matrix homeserver URL, e.g. `https://matrix.example.com` (**enforced**: absolute URL) |
| `MATRIX_ACCESS_TOKEN` | — | Matrix access token (masked in UI) |
| `MATRIX_ROOM_ID` | — | Matrix room ID, e.g. `!abc123:example.com` |
| `UMAMI_URL` | — | Umami analytics endpoint |
| `UMAMI_WEBSITE_ID` | — | Umami website ID |
| `EINK_MODE` | `false` | Force high-contrast E-Ink theme for all users |
| `ICAL_FEED_ENABLED` | `false` | Enable the public iCal feed (all dates / per person) for external calendar apps |
| `ICAL_EVENT_START` | — | Feed event start time in `HH:MM` (24h); empty = all-day events (**enforced**: 0–23 / 0–59) |
| `ICAL_EVENT_DURATION` | `60` | Feed event duration in minutes, used when a start time is set (**enforced**: 1–1440) |
| `ICAL_FEED_KEY` | — | Secret key required in feed URLs (`?key=...`); auto-generated on first enable via the UI |
| `RSS_FEED_ENABLED` | `false` | Enable the public RSS feed of upcoming events for feed readers |
| `RSS_FEED_KEY` | — | Secret key required in the feed URL (`?key=...`); auto-generated on first enable via the UI |
| `UPCOMING_API_ENABLED` | `false` | Enable the public JSON API of upcoming events |
| `UPCOMING_API_KEY` | — | Secret key required in the API URL (`?key=...`); auto-generated on first enable via the UI |
| `HOMEASSISTANT_ENABLED` | `false` | Enable the Home Assistant stats feed |
| `HOMEASSISTANT_KEY` | — | Secret key required in the feed URL (`?key=...`); auto-generated on first enable via the UI |
| `PUSH_ENABLED` | `false` | Enable Web Push browser notifications (requires HTTPS or localhost) |
| `PUSH_VAPID_PUBLIC_KEY` | — | Public VAPID key; auto-generated on first enable via the UI (optional env override) |
| `PUSH_VAPID_PRIVATE_KEY` | — | Private VAPID signing key (masked in the admin UI; optional env override) |
| `FCM_ENABLED` | `false` | Enable Firebase Cloud Messaging push to the Android app |
| `FCM_PROJECT_ID` | — | Firebase project ID used for the FCM HTTP v1 endpoint |
| `FCM_SERVICE_ACCOUNT_JSON` | — | Service-account JSON with the Firebase Messaging API enabled (never logged; masked in the admin UI) |
| `NOTIFY_NEW_ITEMS` | `true` | Notify other users when someone adds a person or event |
| `CARDDAV_ENABLED` | `false` | Enable two-way CardDAV contact sync (requires a configured server URL) |
| `CARDDAV_URL` | — | CardDAV server origin or address book URL, e.g. `https://cloud.example.com` or `.../remote.php/dav/addressbooks/user/contacts/` (**enforced**: absolute URL) |
| `CARDDAV_USERNAME` | — | CardDAV username (Basic auth) |
| `CARDDAV_PASSWORD` | — | CardDAV password / app password (never logged; masked in the admin UI) |
| `CARDDAV_DELETE_POLICY` | `keep` | What happens when a contact is deleted on the server: `keep` = unlink and keep locally, `delete` = remove locally (**enforced**: `keep` or `delete`) |
| `GOOGLE_CONTACTS_ENABLED` | `false` | Enable Google Contacts pull-only sync |
| `GOOGLE_CLIENT_ID` | — | Google OAuth client ID |
| `GOOGLE_CLIENT_SECRET` | — | Google OAuth client secret (masked in UI, never logged) |
| `GOOGLE_REFRESH_TOKEN` | — | Google OAuth refresh token (stored after consent, masked) |
| `GOOGLE_DELETE_POLICY` | `keep` | Deletion policy for Google sync: `keep` or `delete` (**enforced**) |
| `DEMO_USER_ENABLED` | on for `datey.vandijke.xyz`, otherwise off | Provision and publicly advertise the demo account. Read-write shared address book — demo deployments only |
| `DEMO_USER_HANDLE` | `demo` | Demo username, 3–24 chars of `a-z0-9_` |
| `DEMO_USER_PASSWORD` | `demo` | Demo password; shown on the login page, so change it only together with the advertised config |
| `DEMO_USER_EMAIL` | `demo@datey.local` | Optional demo email; a conflicting address is left unset instead of stolen |
| `LEGAL_CONTROLLER_NAME` | — | Operator name published on `/privacy`, `/terms` and `/account/delete`; empty falls back to "the operator of this Datey instance" |
| `LEGAL_CONTACT_EMAIL` | — | Privacy contact address; also enables the email deletion fallback. Empty does not invent an address |
| `LEGAL_CONTACT_ADDRESS` | — | Optional postal address shown with the privacy contact |
| `LEGAL_HOSTING_REGION` | — | Where the server runs, for the transfer paragraph; empty falls back to "the European Union" |

> **Note:** Enforced ranges are validated both at startup and when saving from the admin UI. Invalid values cause the application to exit at startup, or re-render the admin form with an inline error in the UI.

> **Webhook receivers:** each reminder is POSTed as JSON `{"title": "...", "message": "...", "channel": "webhook", "sent_at": "<RFC3339>"}` to every configured URL. When `WEBHOOK_SECRET` is set, requests carry an `X-Datey-Signature: sha256=<hex>` header — recompute the HMAC-SHA256 of the raw body with your shared secret to verify the request came from datey. Use the "Webhook" test button in Settings → Notifications to confirm delivery before wiring up automation.

### Discord, Slack & Matrix Setup

- **Discord** — In your Discord server go to **Server Settings → Integrations → Webhooks → Create Webhook**, copy the webhook URL and paste it as `DISCORD_WEBHOOK_URL`. Test with the Discord test button in Settings → Configuration.
- **Slack** — Create an incoming webhook in **Slack App → Incoming Webhooks** (or via https://api.slack.com/messaging/webhooks), copy the URL and set `SLACK_WEBHOOK_URL`. Test with the Slack test button.
- **Matrix** — In Element go to **Settings → Help & About → Access Token** to copy your access token (`MATRIX_ACCESS_TOKEN`), set the homeserver URL (`MATRIX_HOMESERVER_URL`, e.g. `https://matrix.example.com`) and the room ID (`MATRIX_ROOM_ID`, e.g. `!abc123:example.com` visible in Room Settings → Advanced). Invite your bot user to the room first. Test with the Matrix test button.

### Telegram Bot Setup

Datey can both **send** reminders via Telegram and answer **interactive commands** in a chat. The interactive bot receives updates through a webhook, so it needs a publicly reachable HTTPS URL for your datey instance.

1. Create a bot with [@BotFather](https://t.me/BotFather) and copy the token into `TELEGRAM_BOT_TOKEN`.
2. Generate a random secret and set it as `TELEGRAM_WEBHOOK_SECRET`. This authenticates incoming updates; without it the webhook is disabled (returns `404`).
3. Point Telegram at your instance, passing the same secret as `secret_token`:

   ```bash
   curl -s "https://api.telegram.org/bot${TELEGRAM_BOT_TOKEN}/setWebhook" \
     -d "url=https://your-datey-host/api/telegram/webhook" \
     -d "secret_token=${TELEGRAM_WEBHOOK_SECRET}"
   ```

   Telegram then delivers each update to `POST /api/telegram/webhook` with an `X-Telegram-Bot-Api-Secret-Token` header that datey verifies (constant-time); a mismatched header returns `401`.

4. Chat with the bot and try `/help`, `/upcoming`, `/today`, `/person <name>`, `/search <query>`. Use `/upcoming [days]` to widen the window (defaults to `REMINDER_DAYS`, capped at 365).

Verify the registration with `curl "https://api.telegram.org/bot${TELEGRAM_BOT_TOKEN}/getWebhookInfo"`.

### Per-User Notifications

Each user configures personal delivery targets under **Settings → Notifications** (email address, Telegram chat ID, etc.) for channels the admin has enabled globally. Users may choose **All events** or **Selected groups** scope; the scheduler expands each event into per-user deliveries and honors the scope (group events outside the selection are skipped). Dedup keys are per-user (`channel-event-date-user`) so two users receiving the same event do not suppress each other. When a user has no personal target for an enabled channel, delivery falls back to the global `app_config` value, preserving single-user behavior byte-identically.

Two switch-only channels need no target: **Android app** (`fcm`) enables FCM push to that user's registered devices, and **New item alerts** (`newitems`) opts the user into the real-time / push alerts fired when *another* user adds a person or event. New item alerts are on by default (opt out by unchecking); Android push is off until the user enables it.

### Google Contacts Sync Setup

1. Create a Google Cloud project at https://console.cloud.google.com, enable the **People API**.
2. Configure an OAuth consent screen (External, add scope `https://www.googleapis.com/auth/contacts.readonly`, add your Google account as test user while in testing).
3. Create OAuth credentials (Web application) and add the redirect URI `https://your-datey.example.com/settings/google/callback` (and `http://localhost:6270/settings/google/callback` for local testing).
4. In Datey go to **Settings → Notifications → Google Contacts Sync**, paste the Client ID and Client Secret, save, then press **Connect / Consent** and approve. The refresh token is stored masked; the "Connected" badge appears.
5. Press **Sync Now** or wait for the daily scheduler run (at most once per day after the CardDAV job).

Required scope: `https://www.googleapis.com/auth/contacts.readonly` (pull-only v1; no write-back).

### CardDAV Sync Setup

CardDAV sync keeps your Datey people and birthday events in two-way sync with an external address book. Enable it in **Settings → Notifications** (or via the env vars above) and press **Sync Now** to run the first sync immediately; afterwards it runs automatically once a day.

- **Nextcloud / Baikal / iCloud** — use Basic auth: set `CARDDAV_USERNAME` and `CARDDAV_PASSWORD` (for Nextcloud and iCloud, generate an app password in the account settings). Set `CARDDAV_URL` to your server origin (e.g. `https://cloud.example.com`); the address book is auto-discovered via `/.well-known/carddav`.
- **Google Contacts** — currently behind the OAuth2 seam in the client (`OAuth2Transport` stub); not yet wired up in v1.
- **Deletion policy** — with the default `keep`, deleting a contact on the server only unlinks the local person (they stay in Datey); with `delete`, the local person and their events are removed too. Deleting a person in Datey removes the remote vCard when the policy is `delete`.
- **Credentials** are stored like other secrets (e.g. `SMTP_PASS`) and never rendered in the admin UI — the password field shows a masked placeholder and is left blank to keep the stored value.
- **Notes** map to the vCard `NOTE` field and a vCard `BDAY` becomes a birthday event (including year-less dates such as `--03-15`). Provider properties (`UID`, `REV`, `ETag`) are kept as sync state and never appear in notes.

### Backup & Restore

Backups are plain SQLite files written nightly/weekly/on-demand into `BACKUP_DIR`. Restore is admin-only at **Settings → Backups**:

1. Download the current database as a safety copy.
2. Select a file from `BACKUP_DIR` or upload a `.db` file.
3. Type `RESTORE` exactly to confirm.

The candidate is validated (SQLite magic header + `PRAGMA integrity_check` on a temp copy); invalid files never touch the data directory. On success the file is staged as `<DATA_DIR>/restore-pending.db` with a sentinel (`restore-pending.json`) and a persistent "restore pending — restart to apply" banner appears. The swap happens atomically at next boot before the DB is opened; if the staged file is missing or corrupt at boot it is discarded and boot continues with the existing database. **Restore replaces ALL data.**

## Project Structure

```
datey/
├── main.go                    # Application entry point
├── handlers/
│   └── health.go              # Health check endpoints
├── internal/
│   ├── config/
│   │   └── config.go          # Environment-based configuration + validation
│   ├── db/
│   │   └── db.go              # Database init, seeding, legacy migration
│   ├── logstore/
│   │   ├── store.go           # Ring-buffer log store
│   │   ├── handler.go         # Custom slog handler
│   │   └── otel.go            # OTel bootstrap: traces, metrics, logs
│   ├── notifier/
│   │   ├── notifier.go        # Notifier interface
│   │   ├── registry.go        # Multi-channel notification registry
│   │   ├── email.go           # Email (SMTP) notifier
│   │   ├── gotify.go          # Gotify push notifier
│   │   ├── telegram.go        # Telegram bot notifier
│   │   ├── ntfy.go            # ntfy.sh push notifier
│   │   └── webhook.go         # Generic JSON-POST webhook notifier
│   ├── repository/
│   │   ├── person.go          # Person repository
│   │   ├── event.go           # Event repository
│   │   ├── group.go           # Group repository
│   │   ├── notification_log.go # Notification log repository
│   │   └── recurring_rule.go  # Recurring rule repository
│   ├── scheduler/
│   │   └── scheduler.go       # Daily reminder scheduler
│   ├── session/
│   │   └── store.go           # Cookie session store
│   ├── vcard/
│   │   └── vcard.go           # vCard import/export
│   └── web/
│       ├── handler.go         # Handler struct, routes, dashboard, users
│       ├── auth.go            # Auth middleware, login, setup
│       ├── csrf.go            # CSRF double-submit middleware
│       ├── ratelimit.go       # Login rate limiter
│       ├── apperror.go        # Safe error rendering
│       ├── people.go          # People CRUD + legacy redirects
│       ├── events.go          # Event CRUD
│       ├── groups.go          # Group CRUD
│       ├── settings.go        # Settings, backup, test notifications
│       ├── calendar.go        # Calendar view + API
│       ├── vcard.go           # vCard import/export handlers
│       ├── templates.go       # Template loading + funcMap
│       ├── static/            # CSS assets
│       └── templates/         # Server-rendered HTML templates
├── ent/schema/                # ent ORM schema definitions
├── tests/                     # Playwright E2E tests (separate module)
├── Dockerfile                 # Multi-stage Docker build
├── docker-compose.yml         # Docker Compose configuration
├── .env.example               # Environment variable template
├── .golangci.yml              # golangci-lint configuration
└── go.mod / go.sum            # Go module dependencies
```

## Routes

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/` | Dashboard — upcoming events |
| `GET` | `/people` | List all people (search + group + `?tag=` filter; `?tag=a,b` is AND) |
| `POST` | `/people/{id}/tags` | Add tag to a person |
| `POST` | `/people/{id}/tags/remove` | Remove tag from a person |
| `GET` | `/api/tags` | Tag autocomplete (`?q=prefix`, 10 results) |
| `GET` | `/people/new` | Add a new person |
| `POST` | `/people/new` | Create a person |
| `GET` | `/people/{id}` | View person and their events |
| `POST` | `/people/{id}/delete` | Delete a person |
| `POST` | `/people/import` | Import vCard file |
| `GET` | `/people/export` | Export all people as vCard |
| `GET` | `/people/{id}/vcard` | Export single person as vCard |
| `GET` | `/people/{id}/events/new` | Add event for a person |
| `POST` | `/people/{id}/events/new` | Create an event |
| `POST` | `/events/{id}/delete` | Delete an event |
| `GET` | `/groups` | List groups |
| `POST` | `/groups/create` | Create a group |
| `POST` | `/groups/{id}/delete` | Delete a group |
| `GET` | `/calendar` | Calendar view (with `<noscript>` fallback) |
| `POST` | `/calendar/import` | Preview events from an uploaded `.ics` file |
| `POST` | `/calendar/import/confirm` | Confirm ICS import (skips duplicate events) |
| `GET` | `/api/calendar-events` | Calendar events JSON API |
| `GET` | `/settings` | Notification settings & test |
| `GET` | `/settings/config` | Configuration view |
| `POST` | `/settings/config` | Save configuration (admin only) |
| `GET` | `/settings/subscriptions` | Calendar subscription list (admin only) |
| `POST` | `/settings/subscriptions` | Add a subscription (admin only) |
| `POST` | `/settings/subscriptions/{id}` | Edit a subscription (admin only) |
| `POST` | `/settings/subscriptions/{id}/toggle` | Enable/disable a subscription (admin only) |
| `POST` | `/settings/subscriptions/{id}/refresh` | Sync a subscription now and flash the diff counts (admin only) |
| `POST` | `/settings/subscriptions/{id}/delete` | Delete a subscription, keeping its events (admin only) |
| `GET` | `/settings/logs` | Log viewer |
| `GET` | `/settings/backup` | Backup view |
| `POST` | `/settings/backup` | Run a backup |
| `POST` | `/settings/test/{channel}` | Send test notification |
| `POST` | `/settings/logs/level` | Change log level |
| `POST` | `/settings/eink-toggle` | Toggle E-Ink theme |
| `GET` | `/users` | List users (admin only) |
| `POST` | `/users/create` | Create a user (admin only) |
| `POST` | `/users/{id}/delete` | Delete a user (admin only) |
| `GET` | `/login` | Login page |
| `POST` | `/login` | Login |
| `GET` | `/forgot-password` | Request a password reset link (emailed when the email channel is configured) |
| `POST` | `/forgot-password` | Submit username to request a reset link |
| `GET` | `/reset-password` | Reset-password page (`?token=...` from the emailed link) |
| `POST` | `/reset-password` | Set a new password using a reset token |
| `GET` | `/logout` | Logout |
| `GET` | `/setup` | Initial setup (first run only) |
| `POST` | `/setup` | Create admin user |
| `GET` | `/ical.ics` | Public iCal feed — all dates (`?key=...` required; 404 when disabled) |
| `GET` | `/ical/{personID}.ics` | Public iCal feed — single person's dates (`?key=...` required; 404 when disabled) |

> **iCal feed setup:** how to enable the feed, understand the secret key, subscribe from Google Calendar, and bypass an Authelia/SSO reverse proxy — see [docs/ical-feed.md](docs/ical-feed.md).
| `GET` | `/api/trmnl/stats` | TRMNL JSON stats feed (`Authorization: Bearer <token>` or `?key=...`; 404 when disabled) |
| `GET` | `/rss.xml` | Public RSS 2.0 feed of upcoming events (`?key=...` required; 404 when disabled) |
| `GET` | `/api/upcoming` | Public JSON API of upcoming events (`?key=...` required; `days` optional, max 365; 404 when disabled) |
| `GET` | `/api/homeassistant/stats` | Public JSON stats feed for the Home Assistant plugin (`?key=...` required; 404 when disabled) |
| `GET` | `/api/homeassistant/calendar` | Public HA calendar feed (`?key=...&start=YYYY-MM-DD&end=YYYY-MM-DD`, max 365 days; all-day `start.date`/`end.date`; 404 when disabled) |
| `GET` | `/sw.js` | Service worker for Web Push notifications |
| `POST` | `/push/subscribe` | Store a Web Push subscription (authenticated) |
| `POST` | `/push/unsubscribe` | Remove a Web Push subscription (authenticated) |
| `GET` | `/push/vapid-public-key` | Public VAPID key for establishing browser subscriptions (authenticated) |
| `GET` | `/events/stream` | SSE stream of real-time notifications (authenticated) |
| `POST` | `/api/mcp` | Personal read-only MCP server (Streamable HTTP, `Authorization: Bearer <MCP_TOKEN>`; 401 when `MCP_TOKEN` is unset) |
| `POST` | `/api/v1/devices` | Register an FCM device token `{token, platform}` (authenticated) |
| `DELETE` | `/api/v1/devices` | Unregister an FCM device token `{token}` (authenticated) |
| `GET` | `/health` | Health check |
| `GET` | `/health/db` | Database health check |
| `GET` | `/contacts/*` | Legacy redirects → `/people/*` (301) |
| `GET` | `/settings/api-tokens` | API token management (own tokens only) |
| `POST` | `/settings/api-tokens` | Create an API token (secret shown once) |
| `POST` | `/settings/api-tokens/{id}/revoke` | Revoke an owned API token |
| `POST` | `/settings/api-tokens/{id}/rotate` | Rotate an owned API token (new secret shown once) |

## API Tokens

Scripts and automations can authenticate with a personal API token instead of a session cookie. Create one under **Settings → API Tokens** (optionally with an expiry in days). The raw secret is displayed **once** at creation/rotation — only its SHA-256 hash is stored, so a lost secret must be rotated.

Send the token on every request:

```bash
curl -H "Authorization: Bearer <token>" \
     -F "name=Ada" -F "date=1995-11-20" \
     https://your-datey.example/people/new
```

Behavior:

- Requests with a valid bearer token act as the owning user; invalid, expired, or revoked tokens are rejected with `401` (no information about resource state is leaked).
- Bearer requests bypass CSRF double-submit checks (they carry no browser credentials); browser sessions keep full CSRF protection.
- Every state-changing route still requires an authenticated user — anonymous writes (e.g. `POST /calendar/import`) are rejected and leave data untouched.
- All read-only feeds are key-protected, including the TRMNL feeds (`/api/trmnl/stats`, `/api/trmnl/birthdays`). TRMNL devices use a per-device API token (created/rotated/revoked under Settings → API Tokens) sent as an `Authorization: Bearer` header; a legacy shared `TRMNL_KEY` / `?key=` URL remains supported for existing devices.

## MCP Server

Datey exposes a personal [Model Context Protocol](https://modelcontextprotocol.io/)
server over Streamable HTTP at `POST /api/mcp`. It uses the shared address book
and is independent of session and API-token auth: every request must carry the
static bearer token from `MCP_TOKEN`. Read tools are always available; write
tools are opt-in and only exposed when `MCP_WRITES` is enabled.

```bash
curl -X POST https://datey.example.com/api/mcp \
  -H "Authorization: Bearer $MCP_TOKEN" \
  -H "Content-Type: application/json" \
  -H "Accept: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

Environment variables:

| Variable | Description |
|---|---|
| `MCP_TOKEN` | Shared secret required as `Authorization: Bearer <token>` (constant-time compared). When unset or empty the endpoint is disabled and answers `401` with a JSON-RPC `-32001 unauthorized` error. |
| `MCP_USER_ID` | Optional user ID the calls act as. Defaults to the oldest account. An unknown or non-numeric value fails the tool call; the acting user is reported in every tool result as `user`. |
| `MCP_WRITES` | Opt-in switch for the mutating MCP tools. Truthy values are `1`, `true`, `yes` and `enabled` (case-insensitive); unset, empty or anything else keeps the server read-only: write tools are omitted from `tools/list` and `tools/call` returns a disabled-tool error. |

Protocol notes:

- `POST` only — `GET`/`DELETE` return `405` with `Allow: POST`. Body limit is 4 MiB (`413`), JSON-RPC batch arrays are rejected (`400`), malformed JSON is `-32700`, unknown methods `-32601`, unknown tools `-32602`.
- Supported protocol versions (`MCP-Protocol-Version` header, negotiated on `initialize`; default and fallback `2025-11-25`): `2024-11-05`, `2025-03-26`, `2025-06-18`, `2025-11-25`. Responses carry `Cache-Control: no-store`.
- Notifications (requests without an `id`) are acknowledged with `202` and an empty body.
- Every list tool accepts `limit` (default 100, max 500) and returns `count` (returned rows), `total_matched` (rows before the limit) and the items.

Available tools:

| Tool | Arguments | Description |
|---|---|---|
| `list_upcoming_events` | `days` (1–366, default 30), `limit` | Event occurrences from today through the next N days, with annual recurrence and lunar conversion applied |
| `list_events_in_range` | `start`, `end` (`YYYY-MM-DD`, inclusive; default today → +30 days, max 3660-day span), `limit` | Event occurrences inside an explicit date window |
| `get_person` | `id` or `name` | One person with events, groups, tags, open gift-idea count and next birthday |
| `search_people` | `query`, `group_id`, `limit` | People by partial name and/or group membership, with birthdays and gift-idea counts |
| `list_upcoming_birthdays` | `days` (1–730, default 365), `limit` | Birthdays in the window plus the single next birthday overall and the age each person turns |
| `list_gift_ideas` | `person_id`, `status` (`idea`, `purchased`, `given`, `archived`, `all`), `limit` | Gift ideas with status, price in cents and the person they are for |
| `list_groups` | `limit` | Groups with description, member count and member names |
| `list_recurring_rules` | `include_disabled`, `limit` | Recurring rules with pattern fields and their next occurrence date |

Every tool result carries both a pretty-printed JSON text block and
`structuredContent`; tool-level failures (invalid arguments, unknown person)
return `isError: true` with the message in the text block.

### Write tools (`MCP_WRITES=enabled`)

When `MCP_WRITES` is truthy the same endpoint advertises these tools. Every
write call resolves the acting user exactly like the read tools (`MCP_USER_ID`
or the oldest account), validates arguments strictly (unknown fields, wrong
types, enums, ranges), and reuses the web/REST core functions so validation,
409-style uniqueness conflicts, timestamps, cascades, audit rows and
notifications behave the same. The MCP bearer token remains the only accepted
credential; cookies, sessions and CSRF are never read.

| Tool | Arguments | Description |
|---|---|---|
| `create_person` | `name` or `first_name`/`middle_name`/`last_name`, `notes`, `groups`, `tags`, `notify_birthdays` | Create a person; duplicate display name is a conflict; groups/tags are validated |
| `update_person` | `id` (required) plus any create field | Partial update; groups and tags replace the existing set only when provided |
| `delete_person` | `id` | Delete a person with the existing cascades and photo-file cleanup |
| `create_event` | `person_id`, `type`, `date`, `description`, `notes`, `calendar_system`, `lunar_month`, `lunar_day`, `lunar_leap`, `frequency`, `interval`, `end_date`, `occurrence_count`, `reminder_days` | Create a person event using the shared lunar/frequency validator |
| `update_event` | `id` plus any create field except `person_id` | Partial update; merged result is revalidated |
| `delete_event` | `id` | Delete an event |
| `add_person_tag` / `remove_person_tag` | `person_id`, `tag` | Add/remove a normalized tag on a person |
| `add_relationship` | `person_id`, `to_id`, `type` (`partner`/`parent`/`sibling`/`custom`), `label` | Add a relationship with the existing self-link, parent-loop and duplicate guards |
| `remove_relationship` | `id` (relationship ID) | Remove a relationship |
| `create_person_note` | `person_id`, `note`, `note_date` | Add a dated note to a person |
| `delete_person_note` | `person_id`, `note_id` | Delete a note that belongs to the person |
| `create_gift_idea` | `person_id`, `title`, `notes`, `price_cents`, `url`, `status` | Create a gift idea with URL/price/status validation |
| `update_gift_idea` | `id`, `title`, `notes`, `price_cents`, `clear_price`, `url`, `status` | Partial update; status lifecycle timestamps stay consistent |
| `set_gift_idea_status` | `id`, `status` | Change status using the existing lifecycle transition logic |
| `delete_gift_idea` | `id` | Delete a gift idea |
| `create_recurring_rule` | `name`, `pattern_type`, `month`, `nth`, `weekday`, `day` | Create a rule-backed event using the web form validator |
| `delete_recurring_rule` | `id` | Delete a legacy rule row or a rule-backed event; ordinary events are refused |
| `create_group` *(admin)* | `name`, `description` | Create a uniquely named group |
| `delete_group` *(admin)* | `id` | Delete a group |
| `set_group_members` *(admin)* | `group_id`, `person_ids` | Replace a group's membership (empty array clears it) |
| `add_group_member` / `remove_group_member` *(admin)* | `group_id`, `person_id` | Add/remove one member |
| `create_share_link` | `kind` (`person`/`group`), `id`, `days` (1–90) | Mint an expiring signed share link; returns its URL |
| `register_device` / `unregister_device` | `token`, optional `platform` | Register/unregister an Android FCM token for the acting user; the token is never echoed |
| `set_eink_mode` | `enabled` | Set the acting user's e-ink mode |
| `set_locale` | `locale` (empty clears) | Set the acting user's locale to a supported code |
| `update_notification_settings` | `channels` (`channel`, `enabled`, `target`), `notification_scope_mode`, `notification_scope_group_ids` | Update the acting user's notification channels/scope; targets are validated and never echoed |

Admin-only tools return a `forbidden` tool error unless the resolved user has
the `admin` role. Deliberately excluded from MCP: API-token create/rotate/revoke,
account deletion, admin/secret settings, CSV/vCard/ICS/portable imports, feed-key
rotation, user management, backups, CardDAV/Google/Immich sync and test
endpoints.

Example OpenCode remote MCP configuration:

```json
{
  "mcp": {
    "servers": {
      "datey": {
        "type": "remote",
        "url": "https://datey.example.com/api/mcp",
        "headers": {
          "Authorization": "Bearer {file:/root/.config/opencode/secrets/datey_mcp_token}"
        },
        "oauth": false,
        "disabled": false,
        "codemode": false
      }
    }
  }
}
```

Store the `MCP_TOKEN` value in the referenced secret file and keep it readable
only by its owner (`chmod 600`).

## Adding a Language

1. Copy `internal/i18n/locales/en.json` to `internal/i18n/locales/<code>.json` (code is two lowercase letters, e.g. `fr`, `es`; region variants like `de-DE` map to `de`).
2. Translate every value, keep keys identical. Missing keys fall back to English at runtime; unknown keys render the key itself.
3. Rebuild (`go build -tags fts5` or `docker compose build`) — catalogs are `go:embed`'d, no config change needed.
4. Verify: set `Accept-Language: <code>` or save the language in Settings → Language and reload pages; dashboard, people, and settings strings should appear in the new language.
5. Submit the new JSON file — no code changes required.

## License

MIT
