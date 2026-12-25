<p align="center">
  <img src="static/icons/banner.svg" alt="Sandwitches Banner" width="600px">
</p>

<h1 align="center">🥪 Sandwitches</h1>

<p align="center">
  <strong>Sandwiches so good, they haunt you!</strong>
</p>

<p align="center">
  <a href="https://github.com/martynvdijke/sandwitches/actions/workflows/ci.yaml">
    <img src="https://github.com/martynvdijke/sandwitches/actions/workflows/ci.yaml/badge.svg" alt="CI Status">
  </a>
  <a href="https://github.com/martynvdijke/sandwitches/blob/main/LICENSE">
    <img src="https://img.shields.io/github/license/martynvdijke/sandwitches" alt="License">
  </a>
  <img src="https://img.shields.io/badge/go-1.26+-blue.svg" alt="Go Version">
  <img src="https://img.shields.io/badge/gin-gonic-green.svg" alt="Gin">
</p>

- [✨ Overview](#-overview)
- [🎯 Features](#-features)
  - [TRMNL](#trmnl)
- [📥 Getting Started](#-getting-started)
  - [Environment variables](#environment-variables)
- [Development setup](#development-setup)
  - [Prerequisites](#prerequisites)
  - [Installation](#installation)
- [🧪 Testing & Quality](#-testing--quality)
- [📚 Documentation](#-documentation)

---

## ✨ Overview

Sandwitches is a modern, recipe management platform built with **Go** (Gin, GORM, SQLite, HTMX).
It is made as a hobby project for my girlfriend, who likes to make what I call "fancy" sandwiches (sandwiches that go beyond the Dutch normals), lucky to be me :).
Sandwiches so good you will think they are haunted !.
She wanted to have a way to advertise and share those sandwiches with the family and so I started coding making it happen, in the hopes of getting more fancy sandwiches.

To view the live website go to [sandwitches.vandijke.xyz](https://sandwitches.vandijke.xyz)

![](./docs/overview.png)

## 🎯 Features

Sandwitches comes packed with comprehensive features for recipe management, community engagement, and ordering:

- **🍞 Recipe Management** - Upload and create sandwich recipes with images, ingredients, and instructions
- **👥 Community Page** - Discover and browse sandwiches shared by community members
- **🛒 Ordering System** - Browse recipes and place orders with cart functionality and order tracking
- **⭐ Ratings & Reviews** - Rate recipes on a 1-5 scale with detailed comments
- **🔌 REST API** - Full API access for recipes, tags, ratings, orders, and user management
- **📊 Admin Dashboard** - Comprehensive admin interface for recipe approval and site management
- **🌍 Multi-language Support** - Internationalization for multiple languages
- **📱 Responsive Design** - Mobile-friendly interface with BeerCSS framework
- **🖨️ E-Ink Mode** - High-contrast theme plus a step-by-step cooking mode for e-ink displays
- **🔔 Notifications** - Email and Gotify push notification integration
- **📈 Order Tracking** - Real-time order status tracking with unique tracking tokens
- **📊 Analytics** - Umami analytics integration for tracking user behavior
- **🖨️ TRMNL** - Official [TRMNL](https://trmnl.com/) plugin support (templates in `trmnl/`)

### TRMNL

If you happen to have a TRMNL lying around be sure to check out this [recipe](https://trmnl.com/recipes/247547) which is an official plugin for your TRMNL. The Liquid templates live in the [`trmnl/`](./trmnl/) directory and poll the `/api/v1/recipe-of-the-day` and `/api/v1/users` endpoints.

## 📥 Getting Started

```bash
services:
  sandwitches:
    image: martynvandijke/sandwitches:latest
    container_name: sandwitches
    environment:
     - ALLOWED_HOSTS=localhost,127.0.0.1,[::1]
     - CSRF_TRUSTED_ORIGINS=http://localhost:6270,http://127.0.0.1:6270
     - SECRET_KEY=superdupersecretkey
     - DATABASE_FILE=/config/db.sqlite3
     - MEDIA_ROOT=/config/media
    ports:
      - 6270:6270
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:6270/api/v1/ping"]
      interval: 5s
      timeout: 10s
      retries: 3
    volumes:
      - /path/to/sandwitches:/config
    restart: always
```

### Environment variables

Below is a list of all supported environment variables.

| **Variable**         | **Required** | **Description**                                                                       |
| -------------------- | ------------ | ------------------------------------------------------------------------------------- |
| SECRET_KEY           | Yes          | A unique, secret value used for cryptographic signing and session security.           |
| SESSION_TTL          | No           | Session cookie lifetime as a Go duration (default `2160h` = 90 days; slid while active). |
| ALLOWED_HOSTS        | Yes          | A list of strings representing the host/domain names that this server can serve.      |
| CSRF_TRUSTED_ORIGINS | Yes          | A list of trusted origins for safe cross-site requests (e.g., <https://example.com>). |
| DATABASE_FILE        | No           | The file path to the SQLite database (default `db.sqlite3`).                          |
| MEDIA_ROOT           | No           | The filesystem path to the directory that holds user-uploaded files (default `media`).|
| LOG_FILE             | No           | The file the app writes its logs to (default `{MEDIA_ROOT}/sandwitches.log`). A stale Django-era log at that path is backed up automatically on first start.|
| DEBUG                | No           | Boolean to enable debug mode (default `false`).                                       |
| PORT                 | No           | The port the server listens on (default `6270`).                                      |
| LANGUAGE_CODE        | No           | Default language code (default `en`).                                                 |
| Django_DB_PATH       | No           | Path to an existing Django SQLite DB to auto-migrate data from on first boot.         |
| SEND_EMAIL           | No           | Boolean to enable email notifications.                                                |
| SMTP_USE_TLS         | No           | Boolean (True/False) to enable/disable TLS encryption for outgoing emails.            |
| SMTP_HOST            | No           | The hostname or IP address of the mail server used to send emails.                    |
| SMTP_PORT            | No           | The port number to use for the SMTP server (usually 587 for TLS or 465 for SSL).      |
| SMTP_FROM_NAME       | No           | The display name that appears in the "From" field of outgoing emails.                 |
| SMTP_FROM_EMAIL      | No           | The actual email address used as the sender for system-generated messages.            |
| SMTP_USER            | No           | The username required to authenticate with the SMTP server.                           |
| SMTP_PASSWORD        | No           | The password required to authenticate with the SMTP server.                           |
| GOTIFY_URL           | No           | The base URL of your Gotify server instance for push notifications.                   |
| GOTIFY_TOKEN         | No           | The application-specific token used to authenticate with Gotify.                      |
| UMAMI_HOST           | No           | UMAMI analytics tracking host.                                                        |
| UMAMI_WEBSITE_ID     | No           | UMAMI analytics website id.                                                           |
| OTEL_EXPORTER_OTLP_ENDPOINT | No | OTLP/HTTP collector endpoint (e.g. `http://collector:4318`). Telemetry is disabled unless this or a per-signal `OTEL_EXPORTER_OTLP_{TRACES,METRICS,LOGS}_ENDPOINT` is set. |
| OTEL_SERVICE_NAME    | No           | Overrides the reported `service.name` (default `sandwitches`).                        |
| OTEL_EXPORTER_OTLP_HEADERS | No     | Comma-separated `key=value` headers (e.g. collector auth token).                      |
| OTEL_SDK_DISABLED    | No           | Set to `true` to force-disable all telemetry.                                         |
| OIDC_ENABLED         | No           | Enable Authelia OIDC SSO (default `true` when fully configured; `false`/`0` disables). |
| OIDC_ISSUER_URL      | No           | OIDC issuer URL (default `https://authelia.vandijke.xyz`; alias `OIDC_ISSUER`).       |
| OIDC_CLIENT_ID       | No           | OIDC client ID (default `sandwitches`).                                               |
| OIDC_CLIENT_SECRET_FILE | No        | Path to file containing OIDC client secret (trimmed; preferred over `OIDC_CLIENT_SECRET`). |
| OIDC_CLIENT_SECRET   | No           | OIDC client secret fallback if `*_FILE` unset/empty.                                  |
| OIDC_REDIRECT_URL    | No           | OIDC redirect URL (default `https://sandwitches.vandijke.xyz/api/auth/oidc/callback`). |
| OIDC_SCOPES          | No           | OIDC scopes (default `openid email profile groups`).                                  |
| OIDC_LOGOUT_URL      | No           | OIDC logout URL (default `{issuer}/logout`).                                          |
| SANDWITCHES_MCP_TOKEN | No           | Optional deployment bearer token for the MCP server at `POST /api/mcp` (operator/staff scope). Personal user tokens live hashed in `api_tokens`. |

All other standard OpenTelemetry SDK environment variables (sampler, resource attributes, per-signal protocol/headers/timeouts) are honored as-is. Traces are exported for HTTP requests and GORM/SQLite queries, metrics for HTTP requests and Go runtime statistics, and application logs are bridged to OTLP.

## 🔌 MCP Server

Sandwitches exposes a [Model Context Protocol](https://modelcontextprotocol.io/)
server over Streamable HTTP at `POST /api/mcp`. It speaks JSON-RPC 2.0
(`initialize`, `ping`, `tools/list`, `tools/call`, notifications) and accepts
only `Authorization: Bearer <token>`. Browser sessions, cookies and CSRF tokens
are not accepted on this route.

Two bearer identities are supported:

- **Deployment token** via `SANDWITCHES_MCP_TOKEN`: operator/staff principal
  with `read`, `write` and `staff` scopes and no user account. It can call read
  tools and staff tools, but not user-owned actions (orders, cart, ratings,
  notification preferences/devices), which require a personal token.
- **Personal tokens** stored hash-only in `api_tokens` (SHA-256 hash, owning
  active user and `read`/`write`/`staff` scopes). User-owned writes act as the
  token's owner; staff tools require both the `staff` scope and a staff account.
  Token management HTTP endpoints are intentionally not exposed.

Read tools:

| Tool | Description |
|---|---|
| `list_recipes` | List recipes, newest first, with `search`, `tag`, `is_approved`, `is_highlighted`, `limit` (default 50, max 200) and `offset` filters |
| `get_recipe` | Full recipe details by `id` or `slug`: ingredients, instructions, tags, rating and favorite counts |
| `list_tags` | Recipe tags with slugs and recipe counts, plus `search` and pagination |
| `list_orders` | Orders and line items, newest first, with optional `status` filter and pagination (staff see all; users see their own; never exposes credentials or tracking tokens) |
| `recipe_of_the_day` | Deterministic daily recipe pick with full details |
| `get_stats` | Aggregate counts for recipes, tags, ratings and orders |

Write tools (same validation, ownership, staff and notification side effects as
the REST API; excluded: account deletion, secrets/raw admin settings, token
management):

| Tool | Access | Description |
|---|---|---|
| `create_recipe` | staff | Create and publish a recipe with optional tags |
| `update_recipe` | staff or uploader | Partially update a recipe; tags replace the list when supplied |
| `delete_recipe` | staff or uploader | Delete a recipe (recipes with existing orders are protected) |
| `rate_recipe` | user | Create or replace the caller's rating for a recipe |
| `create_tag` / `update_tag` / `delete_tag` | staff | Manage recipe tags |
| `create_order` | user | Place a single-quantity order as the caller (no tracking token returned) |
| `update_order_status` | staff | Update an order status |
| `add_to_cart` / `update_cart_item` / `remove_from_cart` | user (owner) | Manage the caller's cart |
| `update_settings` | staff | Update safe settings only: `site_name`, `site_description`, `log_level` |
| `register_device` / `unregister_device` | user (owner) | Register or remove a push device token |
| `update_notification_preferences` | user | Patch the caller's notification switches |

Example OpenCode remote MCP configuration:

```json
{
  "mcp": {
    "servers": {
      "sandwitches": {
        "type": "remote",
        "url": "https://sandwitches.vandijke.xyz/api/mcp",
        "headers": {
          "Authorization": "Bearer {file:/root/.config/opencode/secrets/sandwitches_token}"
        },
        "oauth": false,
        "disabled": false,
        "codemode": false
      }
    }
  }
}
```

Store the `SANDWITCHES_MCP_TOKEN` value in the referenced secret file and keep
that file readable only by its owner (`chmod 600`). For user-owned writes,
provision a personal token in `api_tokens` (only its SHA-256 hash is stored)
scoped to the owning account. MCP results never include passwords, email
addresses, device/push tokens, order tracking tokens or raw secrets.

## Development setup

### Prerequisites

- Go 1.26+
- Node.js 24+ (for the webpack frontend build)
- Python 3.13+ with [uv](https://github.com/astral-sh/uv) (for the Playwright UI test suite)
- [Task](https://taskfile.dev/) (optional, wraps common commands)

### Installation

1. **Clone the repository**:

    ```bash
    git clone https://github.com/martynvdijke/sandwitches.git
    cd sandwitches
    ```

2. **Install dependencies and build the frontend**:

    ```bash
    go mod download
    npm install
    npm run build   # builds static assets into static/dist
    ```

3. **Run the server**:

    ```bash
    go run .        # or: task dev (hot reload via air)
    ```

The server listens on port 6270 and the first visit to `/setup` bootstraps the admin account.

## 🧪 Testing & Quality

- **Go unit tests**: `go test ./...`
- **Go linting**: `go vet ./...`
- **UI tests (Playwright)**: `uv sync --dev && uv run playwright install chromium && uv run pytest tests_go`

## 📚 Documentation

- [Go App Reference](docs/GO_APP.md) — project structure, configuration, API endpoints
- [Django → Go Port Guide](docs/PORTING.md) — how the app was ported and how to extend it
- [Play Store review guide](docs/play-store.md) — privacy/deletion URLs, App access demo credentials, data safety answers
- [Legal and GDPR operations](docs/legal.md) — legal page mapping, `.legal` configuration, deletion/export behaviour and EU launch checklist

## Privacy, deletion and demo review

The public legal pages are `GET /privacy`, `GET /terms` and
`GET /account/delete`; all three load without an account. The deletion page is
the URL to publish in Google Play's App content → Data deletion form. In-app,
the Android client exposes the same action under Settings → Delete account,
which calls `DELETE /api/v1/me` with the typed username as confirmation.

The hosted instance can provide a shared, non-admin demo login for store
reviewers (`demo` / `demo` by default). It is public by design, cannot be
deleted, and is enabled automatically only for the hosted
`sandwitches.vandijke.xyz` host unless `DEMO_USER_ENABLED` overrides it. See
[Play Store review guide](docs/play-store.md) for the Console setup and
[Legal and GDPR operations](docs/legal.md) for the exact deletion, export and
retention guarantees operators must support.

---

<p align="center">
  Made with ❤️ for sandwich enthusiasts.
</p>
