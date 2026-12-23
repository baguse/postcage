# Postcage

A self-hosted local email testing sandbox with **SMTP**, **IMAP**, a modern **Web UI**, **REST API**, **WebSocket live logs**, and **Webhooks** — backed by **embedded SQLite** (zero-config single-container mode) or **PostgreSQL**.

## Features

- **SMTP Sink (`:1025`):** Accepts emails with `PLAIN` authentication (supports both `username` and `username@domain`), routes all `RCPT TO` recipients, and parses HTML, plain text, RFC 2047 encoded headers, and attachments. Optional `STARTTLS` supported.
- **IMAP4rev1 + IDLE Server (`:1143`):** Connect desktop email clients like **Mailspring** or **Thunderbird** to browse mailboxes, read messages, search, copy, delete/expunge, and persist `\Seen` / `\Deleted` flags. Optional `STARTTLS` supported.
- **Modern Web UI (`:8080`):**
  - 3-pane master-detail workspace with Light/Dark theme toggle.
  - **HTML / Plain Text / Raw / Inspect** tabs (HTML & deliverability checks + link protocol audit) and **Desktop / Mobile (375px)** responsive preview.
  - Read/unread indicators and **Mark Read/Unread** toggle synced with IMAP `\Seen` flags.
  - Real-time inbox auto-refresh, toast alerts, unread tab badge, and browser desktop notifications via authenticated, user-scoped WebSocket (`/api/ws`).
  - Collapsible live SMTP logs drawer and one-click **✉️ Test Email** sender.
  - Full-text search (`/` shortcut), **Load More** pagination, batch delete, mailbox purge, email forwarding (with attachments), and attachment downloads.
- **Webhooks:** Trigger HTTP `POST` callbacks (`email.received`) via a bounded worker pool with retry backoff, optional HMAC-SHA256 signing (`X-Webhook-Signature: sha256=...`), SSRF protection, a **Test** button, and delivery logs.
- **MCP Server (AI Agent Integration):** Built-in Model Context Protocol server over **Streamable HTTP** (`/mcp`) and **`stdio`** (`postcage mcp`) so AI coding agents can list, search, wait for, and read emails + extracted links directly during testing.
- **Auto-Cleanup (TTL):** Per-user configurable retention (`1h` to `7d`, or `Never`) purged every 5 minutes.

---

## Quick Start (Single Container — Zero Dependencies)

Run with embedded SQLite out of the box (no external database needed):
```bash
docker build -t postcage .
docker run -d \
  -p 8080:8080 -p 1025:1025 -p 1143:1143 \
  -v postcage_data:/app/data \
  --name postcage \
  postcage
```

## Quick Start (Debian / Ubuntu `.deb` or RHEL / Fedora `.rpm` + `systemd`)

Build and install on Debian/Ubuntu:
```bash
./packaging/deb/build-deb.sh 0.1.0 amd64
sudo apt install ./dist/postcage_0.1.0_amd64.deb
```

Build and install on RHEL/Fedora/Rocky:
```bash
./packaging/rpm/build-rpm.sh 0.1.0 amd64
sudo dnf install ./dist/postcage-0.1.0-1.x86_64.rpm
```

The service starts automatically via `systemd` (`postcage.service`). To customize ports (`HTTP_ADDR`, `SMTP_ADDR`, `IMAP_ADDR`) or switch to PostgreSQL, edit `/etc/postcage/postcage.env` and restart:
```bash
sudo nano /etc/postcage/postcage.env
sudo systemctl restart postcage
```

## Quick Start (Alpine Linux OpenRC & Void Linux runit)

### Alpine Linux (OpenRC)
```bash
sudo ./packaging/openrc/install.sh
sudo rc-update add postcage default
sudo rc-service postcage start
```

### Void Linux (runit)
```bash
sudo ./packaging/runit/install.sh
sudo sv status postcage
```
*(Both use `/etc/postcage/postcage.env` for `HTTP_ADDR`, `SMTP_ADDR`, `IMAP_ADDR`, and `DATABASE_URL`.)*

## Quick Start (Docker Compose + PostgreSQL)

1. Copy the example environment file or edit `.env.production`:
   ```bash
   cp .env.example .env.production
   ```
   Update `POSTGRES_PASSWORD` and the matching password in `DATABASE_URL` inside `.env.production`.

2. Start PostgreSQL and the app:
   ```bash
   docker compose --env-file .env.production up -d --build
   ```

3. Open the Web UI at `http://localhost:8080`, register an account, and start sending emails.

---

## Local Development (Without Docker)

### Prerequisites
- Go `1.26+`
- PostgreSQL *(optional — uses embedded SQLite by default when `DATABASE_URL` is unset)*

### Run the Server
```bash
# Embedded SQLite (default):
go run ./cmd/server

# Or with PostgreSQL:
export DATABASE_URL="postgres://admin:secret@localhost:6547/postcage?sslmode=disable"
go run ./cmd/server
```
Database tables and indexes are created automatically on startup.

### Send Sample Test Emails
[cmd/testmail/main.go](cmd/testmail/main.go) sends 7 sample emails (plain text, HTML, multipart, attachments, RFC 2047 subject) to `localhost:1025` using `baguse` / `1234`:
```bash
go run ./cmd/testmail
```

### Run Automated Tests
```bash
go test ./...
```

---

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `DATABASE_URL` | `sqlite://data/postcage.db` | Database URL (`postgres://...` for PostgreSQL, or `sqlite://...` / file path for SQLite) |
| `HTTP_ADDR` | `:8080` | HTTP server listen address |
| `SMTP_ADDR` | `0.0.0.0:1025` | SMTP server listen address |
| `IMAP_ADDR` | `0.0.0.0:1143` | IMAP server listen address |
| `WEB_DIR` | `web` | Path to static web UI assets |
| `HTTP_PORT` | `8080` | Host port mapped in `docker-compose.yml` |
| `SMTP_PORT` | `1025` | Host port mapped in `docker-compose.yml` |
| `IMAP_PORT` | `1143` | Host port mapped in `docker-compose.yml` |
| `POSTGRES_USER` | `postcage` | PostgreSQL user (Docker Compose) |
| `POSTGRES_PASSWORD` | — | PostgreSQL password (Docker Compose) |
| `POSTGRES_DB` | `postcage` | PostgreSQL database name (Docker Compose) |
| `TLS_CERT_FILE` | — | Path to TLS certificate PEM for SMTP/IMAP `STARTTLS` |
| `TLS_KEY_FILE` | — | Path to TLS private key PEM for SMTP/IMAP `STARTTLS` |
| `HTTP_TLS` | `false` | Serve HTTPS on `HTTP_ADDR` when TLS cert/key are set |
| `ALLOW_PRIVATE_WEBHOOKS` | `false` | Allow webhook targets on `localhost` / private IPs (for local testing) |

---

## SMTP Routing & Sending

Postcage routes incoming mail based on the recipient address:

- **`<username>@<domain>`** → delivered to `<username>`'s `inbox` mailbox.
- **`<mailbox>.<username>@<domain>`** → delivered to `<username>`'s `<mailbox>` (auto-created if it does not exist).

Example using `swaks`:
```bash
swaks --to qa.baguse@localhost \
      --from app@example.com \
      --server localhost:1025 \
      --auth PLAIN \
      --auth-user baguse \
      --auth-password 1234 \
      --header "Subject: Password Reset" \
      --body "Your verification code is 123456."
```

---

## Language & Framework Examples

### Node.js (`nodemailer`)
```js
import nodemailer from 'nodemailer';

const transporter = nodemailer.createTransport({
  host: 'localhost',
  port: 1025,
  secure: false,
  auth: {
    user: 'baguse',
    pass: '1234',
  },
});

await transporter.sendMail({
  from: '"My App" <noreply@app.local>',
  to: 'baguse@sandbox.local', // or 'qa.baguse@sandbox.local' for the 'qa' mailbox
  subject: 'Verify your account',
  text: 'Your code is 123456',
  html: '<p>Your code is <strong>123456</strong></p>',
});
```

### Python (`smtplib`)
```python
import smtplib
from email.message import EmailMessage

msg = EmailMessage()
msg["Subject"] = "Verify your account"
msg["From"] = "noreply@app.local"
msg["To"] = "baguse@sandbox.local"
msg.set_content("Your code is 123456")

with smtplib.SMTP("localhost", 1025) as server:
    server.login("baguse", "1234")
    server.send_message(msg)
```

### Go (`net/smtp`)
```go
auth := smtp.PlainAuth("", "baguse", "1234", "localhost")
msg := []byte("From: noreply@app.local\r\nTo: baguse@sandbox.local\r\nSubject: Hello\r\n\r\nTest body")
err := smtp.SendMail("localhost:1025", auth, "noreply@app.local", []string{"baguse@sandbox.local"}, msg)
```

### Laravel / PHP (`.env`)
```env
MAIL_MAILER=smtp
MAIL_HOST=localhost
MAIL_PORT=1025
MAIL_USERNAME=baguse
MAIL_PASSWORD=1234
MAIL_ENCRYPTION=null
MAIL_FROM_ADDRESS=noreply@app.local
```

### Reading Emails via REST API (`curl`)
```bash
# 1. Login to get your X-API-Key (or click "🔑 API Key" in the Web UI)
API_KEY=$(curl -s -X POST http://localhost:8080/api/login \
  -H "Content-Type: application/json" \
  -d '{"username":"baguse","password":"1234"}' | jq -r .api_key)

# 2. List mailboxes
curl -s http://localhost:8080/api/mailboxes -H "X-API-Key: $API_KEY"

# 3. Search emails
curl -s "http://localhost:8080/api/search?q=Verify" -H "X-API-Key: $API_KEY"
```

---

## Connecting Desktop Email Clients (Mailspring / Thunderbird)

Clients like Mailspring require a domain with a TLD (use `@sandbox.local` or `@localhost.test` instead of `@localhost`). Both IMAP and SMTP authentication accept either `username` or `username@domain`:

- **Email Address:** `<username>@sandbox.local`
- **IMAP:** Server `localhost`, Port `1143`, Security `None` (no SSL/TLS), Username `<username>@sandbox.local`, Password `<your-password>`
- **SMTP:** Server `localhost`, Port `1025`, Security `None` (no SSL/TLS), Username `<username>@sandbox.local`, Password `<your-password>`

Quick CLI check with `curl`:
```bash
# List mailboxes
curl -u baguse:1234 "imap://localhost:1143/"

# Fetch the 1st message in INBOX
curl -u baguse:1234 "imap://localhost:1143/INBOX;MAILINDEX=1"
```

---

## HTTP API Reference

All `/api/*` endpoints (except `/api/register`, `/api/login`, and `/api/ws`) require the `X-API-Key` header returned by `/api/register` or `/api/login`.

### Public
- `POST /api/register` — Register a user (`{"username", "password"}`, rate-limited)
- `POST /api/login` — Authenticate and retrieve `api_key` (rate-limited)
- `GET /api/ws?api_key=<key>` — Authenticated, user-scoped WebSocket stream for live `auth` and `email` events
- `GET /health` — Health check (`{"status": "ok"}`)

### Account & Mailboxes
- `GET /api/me` — Get current user info & `ttl`
- `PUT /api/ttl` — Update auto-delete retention (`{"ttl_hours": 24}`)
- `GET /api/mailboxes` — List mailboxes
- `POST /api/mailboxes` — Create mailbox (`{"name": "qa"}`)
- `DELETE /api/mailboxes/{id}` — Delete mailbox and its emails
- `DELETE /api/mailboxes/{id}/emails` — Purge all emails in a mailbox

### Emails & Search
- `GET /api/mailboxes/{id}/emails?limit=50&offset=0` — List emails in a mailbox (paginated, max 200)
- `GET /api/emails/{id}` — Get email details and attachments metadata
- `GET /api/emails/{id}/raw` — Get raw RFC822 message source
- `PUT /api/emails/{id}/read` — Mark email read or unread (`{"read": true}`)
- `DELETE /api/emails/{id}` — Delete an email
- `POST /api/emails/batch-delete` — Delete multiple emails (`{"ids": [...]}`)
- `POST /api/emails/{id}/forward` — Copy/forward email with attachments (`{"to": ["other@localhost"]}`)
- `POST /api/test-email` — Send a sample test email into the current/inbox mailbox
- `GET /api/attachments/{id}` — Download attachment binary
- `GET /api/search?q=<query>` — Search emails by subject, sender, or body

### Webhooks
- `GET /api/webhooks` — List webhooks (secrets redacted; `has_secret` indicates signing)
- `POST /api/webhooks` — Create webhook (`{"url", "secret", "events"}`)
- `PUT /api/webhooks/{id}/toggle` — Enable/pause webhook
- `POST /api/webhooks/{id}/test` — Send a test `webhook.test` payload
- `DELETE /api/webhooks/{id}` — Delete webhook
- `GET /api/webhooks/{id}/logs` — View recent delivery logs

---

## MCP Server (AI Agent Integration)

Postcage exposes an MCP server with the following tools:
- `list_mailboxes`, `list_emails`, `get_email` (with `mark_read` and automatic URL extraction), `wait_for_email`, `search_emails`, `delete_email`, `purge_mailbox`.

### Option 1: Streamable HTTP (`/mcp`)
Works out of the box with Docker, `.deb`, `.rpm`, and local runs:
```json
{
  "mcpServers": {
    "postcage": {
      "url": "http://localhost:8080/mcp",
      "headers": {
        "X-API-Key": "<your-api-key>"
      }
    }
  }
}
```

### Option 2: `stdio` (`postcage mcp`)
```json
{
  "mcpServers": {
    "postcage": {
      "command": "postcage",
      "args": ["mcp"],
      "env": {
        "POSTCAGE_API_KEY": "<your-api-key>",
        "DATABASE_URL": "sqlite://data/postcage.db"
      }
    }
  }
}
```

---

## CI/CD & Releases

- **Docker Hub ([.github/workflows/docker.yml](file:///myproject/project/personal/postcage/.github/workflows/docker.yml)):** Runs tests and pushes multi-arch (`linux/amd64`, `linux/arm64`) images to `${{ secrets.DOCKERHUB_USERNAME }}/postcage` on pushes to `master`/`main` and `v*` tags. Requires repository secrets `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN`.
- **Packages & GitHub Releases ([.github/workflows/release.yml](file:///myproject/project/personal/postcage/.github/workflows/release.yml)):** Builds `.deb` (`amd64`, `arm64`), `.rpm` (`x86_64`, `aarch64`), and `.tar.gz` bundles (with OpenRC & runit scripts) as workflow artifacts, and attaches them to a GitHub Release on `v*` tags.
