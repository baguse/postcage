package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/email-sandbox/internal/models"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

type SQLiteStore struct {
	db *sql.DB
	mu sync.Mutex
}

var _ Store = (*SQLiteStore)(nil)

func NewSQLite(ctx context.Context, connStr string) (*SQLiteStore, error) {
	dsn := strings.TrimPrefix(connStr, "sqlite://")
	if dsn == "" {
		dsn = "email-sandbox.db"
	}

	if dsn != ":memory:" && !strings.HasPrefix(dsn, "file:") {
		if dir := filepath.Dir(dsn); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return nil, fmt.Errorf("create sqlite dir: %w", err)
			}
		}
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;`); err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlite pragmas: %w", err)
	}

	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) Close() {
	s.db.Close()
}

func (s *SQLiteStore) Migrate(ctx context.Context) error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			username TEXT UNIQUE,
			password_hash TEXT,
			api_key TEXT UNIQUE NOT NULL,
			ttl_hours INTEGER DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS mailboxes (
			id TEXT PRIMARY KEY,
			user_id TEXT REFERENCES users(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS emails (
			id TEXT PRIMARY KEY,
			uid INTEGER NOT NULL,
			mailbox_id TEXT REFERENCES mailboxes(id) ON DELETE CASCADE,
			from_addr TEXT,
			to_addrs TEXT DEFAULT '[]',
			cc_addrs TEXT DEFAULT '[]',
			subject TEXT,
			raw_email BLOB,
			html_body TEXT,
			text_body TEXT,
			flags TEXT DEFAULT '[]',
			received_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS attachments (
			id TEXT PRIMARY KEY,
			email_id TEXT REFERENCES emails(id) ON DELETE CASCADE,
			filename TEXT,
			mime_type TEXT,
			size INTEGER,
			data BLOB,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS webhooks (
			id TEXT PRIMARY KEY,
			user_id TEXT REFERENCES users(id) ON DELETE CASCADE,
			url TEXT NOT NULL,
			secret TEXT NOT NULL DEFAULT '',
			events TEXT NOT NULL DEFAULT 'email.received',
			active INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS webhook_logs (
			id TEXT PRIMARY KEY,
			webhook_id TEXT REFERENCES webhooks(id) ON DELETE CASCADE,
			email_id TEXT REFERENCES emails(id) ON DELETE CASCADE,
			status_code INTEGER NOT NULL DEFAULT 0,
			response TEXT NOT NULL DEFAULT '',
			success INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_emails_mailbox ON emails(mailbox_id, received_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_emails_uid ON emails(mailbox_id, uid)`,
		`CREATE INDEX IF NOT EXISTS idx_mailboxes_user ON mailboxes(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_attachments_email ON attachments(email_id)`,
		`CREATE INDEX IF NOT EXISTS idx_webhooks_user ON webhooks(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_webhook_logs_webhook ON webhook_logs(webhook_id, created_at DESC)`,
	}

	for _, q := range queries {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("sqlite migration failed: %w\nQuery: %s", err, q)
		}
	}
	return nil
}

// Users

func (s *SQLiteStore) GetUserByAPIKey(ctx context.Context, apiKey string) (*models.User, error) {
	var u models.User
	err := s.db.QueryRowContext(ctx,
		`SELECT id, COALESCE(username, ''), api_key, created_at FROM users WHERE api_key = ?`, apiKey,
	).Scan(&u.ID, &u.Username, &u.APIKey, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &u, err
}

func (s *SQLiteStore) GetUserByUsername(ctx context.Context, username string) (*models.User, error) {
	var u models.User
	err := s.db.QueryRowContext(ctx,
		`SELECT id, COALESCE(username, ''), COALESCE(password_hash, ''), api_key, COALESCE(ttl_hours, 0), created_at FROM users WHERE username = ?`, username,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.APIKey, &u.TTL, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &u, err
}

func (s *SQLiteStore) GetUserByID(ctx context.Context, id string) (*models.User, error) {
	var u models.User
	err := s.db.QueryRowContext(ctx,
		`SELECT id, COALESCE(username, ''), api_key, COALESCE(ttl_hours, 0), created_at FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.Username, &u.APIKey, &u.TTL, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &u, err
}

func (s *SQLiteStore) UpdateTTL(ctx context.Context, userID string, ttlHours int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET ttl_hours = ? WHERE id = ?`, ttlHours, userID)
	return err
}

func (s *SQLiteStore) PurgeExpiredEmails(ctx context.Context) (int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, ttl_hours FROM users WHERE ttl_hours > 0`)
	if err != nil {
		return 0, err
	}
	type userTTL struct {
		id  string
		hrs int
	}
	var users []userTTL
	for rows.Next() {
		var u userTTL
		if err := rows.Scan(&u.id, &u.hrs); err != nil {
			rows.Close()
			return 0, err
		}
		users = append(users, u)
	}
	rows.Close()

	var total int64
	for _, u := range users {
		cutoff := time.Now().UTC().Add(-time.Duration(u.hrs) * time.Hour)
		res, err := s.db.ExecContext(ctx,
			`DELETE FROM emails WHERE mailbox_id IN (SELECT id FROM mailboxes WHERE user_id = ?) AND received_at < ?`,
			u.id, cutoff,
		)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

func (s *SQLiteStore) CreateUser(ctx context.Context, username, passwordHash, apiKey string) (*models.User, error) {
	id := uuid.NewString()
	now := time.Now().UTC()
	var uname interface{} = username
	if username == "" {
		uname = nil
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO users (id, username, password_hash, api_key, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, uname, passwordHash, apiKey, now,
	)
	if err != nil {
		return nil, err
	}
	return &models.User{
		ID:           id,
		Username:     username,
		PasswordHash: passwordHash,
		APIKey:       apiKey,
		CreatedAt:    now,
	}, nil
}

func (s *SQLiteStore) FindOrCreateUser(ctx context.Context, apiKey string) (*models.User, error) {
	u, err := s.GetUserByAPIKey(ctx, apiKey)
	if err != nil || u != nil {
		return u, err
	}
	u, err = s.CreateUser(ctx, "", "", apiKey)
	if err != nil {
		return s.GetUserByAPIKey(ctx, apiKey)
	}
	return u, nil
}

// Mailboxes

func (s *SQLiteStore) CreateMailbox(ctx context.Context, userID, name string) (*models.Mailbox, error) {
	id := uuid.NewString()
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO mailboxes (id, user_id, name, created_at) VALUES (?, ?, ?, ?)`,
		id, userID, name, now,
	)
	if err != nil {
		return nil, err
	}
	return &models.Mailbox{ID: id, UserID: userID, Name: name, CreatedAt: now}, nil
}

func (s *SQLiteStore) GetMailboxesByUser(ctx context.Context, userID string) ([]models.Mailbox, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, name, created_at FROM mailboxes WHERE user_id = ? ORDER BY created_at DESC`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	mailboxes := make([]models.Mailbox, 0)
	for rows.Next() {
		var m models.Mailbox
		if err := rows.Scan(&m.ID, &m.UserID, &m.Name, &m.CreatedAt); err != nil {
			return nil, err
		}
		mailboxes = append(mailboxes, m)
	}
	return mailboxes, nil
}

func (s *SQLiteStore) GetMailbox(ctx context.Context, id string) (*models.Mailbox, error) {
	var m models.Mailbox
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, name, created_at FROM mailboxes WHERE id = ?`, id,
	).Scan(&m.ID, &m.UserID, &m.Name, &m.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &m, err
}

func (s *SQLiteStore) DeleteMailbox(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM emails WHERE mailbox_id = ?`, id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM mailboxes WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) GetMailboxByName(ctx context.Context, userID, name string) (*models.Mailbox, error) {
	var m models.Mailbox
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, name, created_at FROM mailboxes WHERE user_id = ? AND name = ?`, userID, name,
	).Scan(&m.ID, &m.UserID, &m.Name, &m.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &m, err
}

func (s *SQLiteStore) FindOrCreateMailbox(ctx context.Context, userID, name string) (*models.Mailbox, error) {
	m, err := s.GetMailboxByName(ctx, userID, name)
	if err != nil || m != nil {
		return m, err
	}
	return s.CreateMailbox(ctx, userID, name)
}

func (s *SQLiteStore) GetOrCreateDefaultMailbox(ctx context.Context) (*models.User, *models.Mailbox, error) {
	user, err := s.FindOrCreateUser(ctx, "default-api-key")
	if err != nil {
		return nil, nil, err
	}
	mailbox, err := s.FindOrCreateMailbox(ctx, user.ID, "default")
	if err != nil {
		return nil, nil, err
	}
	return user, mailbox, nil
}

func (s *SQLiteStore) RenameMailbox(ctx context.Context, userID, oldName, newName string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE mailboxes SET name = ? WHERE user_id = ? AND name = ?`, newName, userID, oldName,
	)
	return err
}

func (s *SQLiteStore) GetMailboxStats(ctx context.Context, mailboxID string) (*MailboxStats, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT uid, COALESCE(flags, '[]'), LENGTH(raw_email) FROM emails WHERE mailbox_id = ?`, mailboxID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	st := &MailboxStats{UIDNext: 1}
	for rows.Next() {
		var uid uint32
		var flagsJSON string
		var size int64
		if err := rows.Scan(&uid, &flagsJSON, &size); err != nil {
			return nil, err
		}
		st.NumMessages++
		st.TotalSize += size
		if uid >= st.UIDNext {
			st.UIDNext = uid + 1
		}
		flags := decodeStringSlice(flagsJSON)
		seen := false
		for _, f := range flags {
			if strings.EqualFold(f, `\Seen`) {
				seen = true
				break
			}
		}
		if !seen {
			st.NumUnseen++
		}
	}
	return st, nil
}

// Emails

func encodeAddresses(addrs []mail.Address) string {
	list := make([]string, len(addrs))
	for i, a := range addrs {
		list[i] = a.String()
	}
	b, _ := json.Marshal(list)
	return string(b)
}

func decodeAddresses(raw string, multi bool) []mail.Address {
	var strs []string
	_ = json.Unmarshal([]byte(raw), &strs)
	var out []mail.Address
	for _, s := range strs {
		if multi {
			if parsed, err := mail.ParseAddressList(s); err == nil {
				for _, p := range parsed {
					out = append(out, *p)
				}
			}
		} else if parsed, err := mail.ParseAddress(s); err == nil {
			out = append(out, *parsed)
		}
	}
	return out
}

func encodeStringSlice(vals []string) string {
	if vals == nil {
		vals = []string{}
	}
	b, _ := json.Marshal(vals)
	return string(b)
}

func decodeStringSlice(raw string) []string {
	var out []string
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func (s *SQLiteStore) nextUID(ctx context.Context) (uint32, error) {
	var maxUID sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(uid) FROM emails`).Scan(&maxUID); err != nil {
		return 0, err
	}
	if !maxUID.Valid {
		return 1, nil
	}
	return uint32(maxUID.Int64) + 1, nil
}

func (s *SQLiteStore) CreateEmail(ctx context.Context, e *models.Email) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	uid, err := s.nextUID(ctx)
	if err != nil {
		return err
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	if !e.ReceivedAt.IsZero() {
		now = e.ReceivedAt
	}

	_, err = s.db.ExecContext(ctx,
		`INSERT INTO emails (id, uid, mailbox_id, from_addr, to_addrs, cc_addrs, subject, raw_email, html_body, text_body, flags, received_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, uid, e.MailboxID, e.FromAddr, encodeAddresses(e.ToAddrs), encodeAddresses(e.CCAddrs),
		e.Subject, e.RawEmail, e.HTMLBody, e.TextBody, encodeStringSlice(e.Flags), now,
	)
	if err != nil {
		return err
	}
	e.ID = id
	e.UID = uid
	e.ReceivedAt = now
	return nil
}

func (s *SQLiteStore) GetEmailsByMailbox(ctx context.Context, mailboxID string, limit, offset int) ([]models.Email, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, mailbox_id, from_addr, to_addrs, cc_addrs, subject, COALESCE(flags, '[]'), received_at
		 FROM emails WHERE mailbox_id = ? ORDER BY received_at DESC LIMIT ? OFFSET ?`,
		mailboxID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	emails := make([]models.Email, 0)
	for rows.Next() {
		var e models.Email
		var toJSON, ccJSON, flagsJSON string
		if err := rows.Scan(&e.ID, &e.MailboxID, &e.FromAddr, &toJSON, &ccJSON, &e.Subject, &flagsJSON, &e.ReceivedAt); err != nil {
			return nil, err
		}
		e.ToAddrs = decodeAddresses(toJSON, false)
		e.CCAddrs = decodeAddresses(ccJSON, true)
		e.Flags = decodeStringSlice(flagsJSON)
		emails = append(emails, e)
	}
	return emails, nil
}

func (s *SQLiteStore) GetEmail(ctx context.Context, id string) (*models.Email, error) {
	var e models.Email
	var toJSON, ccJSON, flagsJSON string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, mailbox_id, from_addr, to_addrs, cc_addrs, subject, raw_email, html_body, text_body, COALESCE(flags, '[]'), received_at
		 FROM emails WHERE id = ?`, id,
	).Scan(&e.ID, &e.MailboxID, &e.FromAddr, &toJSON, &ccJSON, &e.Subject, &e.RawEmail, &e.HTMLBody, &e.TextBody, &flagsJSON, &e.ReceivedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.ToAddrs = decodeAddresses(toJSON, false)
	e.CCAddrs = decodeAddresses(ccJSON, true)
	e.Flags = decodeStringSlice(flagsJSON)
	if atts, err := s.GetAttachmentsByEmail(ctx, e.ID); err == nil {
		e.Attachments = atts
	}
	return &e, nil
}

func (s *SQLiteStore) DeleteEmail(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM emails WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) DeleteEmailsBatch(ctx context.Context, userID string, ids []string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]interface{}, 0, len(ids)+1)
	args = append(args, userID)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := fmt.Sprintf(
		`DELETE FROM emails WHERE mailbox_id IN (SELECT id FROM mailboxes WHERE user_id = ?) AND id IN (%s)`,
		strings.Join(placeholders, ","),
	)
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *SQLiteStore) DeleteAllEmailsInMailbox(ctx context.Context, mailboxID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM emails WHERE mailbox_id = ?`, mailboxID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *SQLiteStore) GetRawEmail(ctx context.Context, id string) ([]byte, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT raw_email FROM emails WHERE id = ?`, id).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return raw, err
}

func (s *SQLiteStore) SearchEmails(ctx context.Context, userID, query string) ([]models.Email, error) {
	like := "%" + strings.ToLower(query) + "%"
	rows, err := s.db.QueryContext(ctx,
		`SELECT e.id, e.mailbox_id, e.from_addr, e.to_addrs, e.cc_addrs, e.subject, COALESCE(e.flags, '[]'), e.received_at
		 FROM emails e
		 JOIN mailboxes m ON e.mailbox_id = m.id
		 WHERE m.user_id = ?
		   AND (LOWER(e.subject) LIKE ? OR LOWER(e.from_addr) LIKE ? OR LOWER(e.text_body) LIKE ?)
		 ORDER BY e.received_at DESC
		 LIMIT 50`,
		userID, like, like, like,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	emails := make([]models.Email, 0)
	for rows.Next() {
		var e models.Email
		var toJSON, ccJSON, flagsJSON string
		if err := rows.Scan(&e.ID, &e.MailboxID, &e.FromAddr, &toJSON, &ccJSON, &e.Subject, &flagsJSON, &e.ReceivedAt); err != nil {
			return nil, err
		}
		e.ToAddrs = decodeAddresses(toJSON, false)
		e.CCAddrs = decodeAddresses(ccJSON, true)
		e.Flags = decodeStringSlice(flagsJSON)
		emails = append(emails, e)
	}
	return emails, nil
}

func (s *SQLiteStore) GetEmailsByMailboxWithRaw(ctx context.Context, mailboxID string) ([]models.Email, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, uid, mailbox_id, from_addr, to_addrs, cc_addrs, subject, raw_email, COALESCE(flags, '[]'), received_at
		 FROM emails WHERE mailbox_id = ? ORDER BY uid ASC`, mailboxID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var emails []models.Email
	for rows.Next() {
		var e models.Email
		var toJSON, ccJSON, flagsJSON string
		if err := rows.Scan(&e.ID, &e.UID, &e.MailboxID, &e.FromAddr, &toJSON, &ccJSON, &e.Subject, &e.RawEmail, &flagsJSON, &e.ReceivedAt); err != nil {
			return nil, err
		}
		e.ToAddrs = decodeAddresses(toJSON, false)
		e.CCAddrs = decodeAddresses(ccJSON, true)
		e.Flags = decodeStringSlice(flagsJSON)
		emails = append(emails, e)
	}
	return emails, nil
}

func (s *SQLiteStore) UpdateEmailFlags(ctx context.Context, emailID string, flags []string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE emails SET flags = ? WHERE id = ?`, encodeStringSlice(flags), emailID)
	return err
}

func (s *SQLiteStore) CopyEmailToMailbox(ctx context.Context, emailID, targetMailboxID string) (uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	uid, err := s.nextUID(ctx)
	if err != nil {
		return 0, err
	}
	newID := uuid.NewString()
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO emails (id, uid, mailbox_id, from_addr, to_addrs, cc_addrs, subject, raw_email, html_body, text_body, flags, received_at)
		 SELECT ?, ?, ?, from_addr, to_addrs, cc_addrs, subject, raw_email, html_body, text_body, flags, received_at
		 FROM emails WHERE id = ?`,
		newID, uid, targetMailboxID, emailID,
	)
	return uid, err
}

// Attachments

func (s *SQLiteStore) CreateAttachment(ctx context.Context, a *models.Attachment) error {
	id := uuid.NewString()
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO attachments (id, email_id, filename, mime_type, size, data, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, a.EmailID, a.Filename, a.MimeType, a.Size, a.Data, now,
	)
	if err != nil {
		return err
	}
	a.ID = id
	a.CreatedAt = now
	return nil
}

func (s *SQLiteStore) GetAttachmentsByEmail(ctx context.Context, emailID string) ([]models.Attachment, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email_id, filename, mime_type, size, created_at FROM attachments WHERE email_id = ? ORDER BY created_at`, emailID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	attachments := make([]models.Attachment, 0)
	for rows.Next() {
		var a models.Attachment
		if err := rows.Scan(&a.ID, &a.EmailID, &a.Filename, &a.MimeType, &a.Size, &a.CreatedAt); err != nil {
			return nil, err
		}
		attachments = append(attachments, a)
	}
	return attachments, nil
}

func (s *SQLiteStore) GetAttachment(ctx context.Context, id string) (*models.Attachment, error) {
	var a models.Attachment
	err := s.db.QueryRowContext(ctx,
		`SELECT id, email_id, filename, mime_type, size, data, created_at FROM attachments WHERE id = ?`, id,
	).Scan(&a.ID, &a.EmailID, &a.Filename, &a.MimeType, &a.Size, &a.Data, &a.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &a, err
}

// Webhooks

func (s *SQLiteStore) CreateWebhook(ctx context.Context, userID, url, secret, events string) (*models.Webhook, error) {
	id := uuid.NewString()
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO webhooks (id, user_id, url, secret, events, active, created_at) VALUES (?, ?, ?, ?, ?, 1, ?)`,
		id, userID, url, secret, events, now,
	)
	if err != nil {
		return nil, err
	}
	return &models.Webhook{
		ID:        id,
		UserID:    userID,
		URL:       url,
		Secret:    secret,
		HasSecret: secret != "",
		Events:    events,
		Active:    true,
		CreatedAt: now,
	}, nil
}

func (s *SQLiteStore) GetWebhooksByUser(ctx context.Context, userID string) ([]models.Webhook, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, url, secret, events, active, created_at FROM webhooks WHERE user_id = ? ORDER BY created_at DESC`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var webhooks []models.Webhook
	for rows.Next() {
		var w models.Webhook
		var active int
		if err := rows.Scan(&w.ID, &w.UserID, &w.URL, &w.Secret, &w.Events, &active, &w.CreatedAt); err != nil {
			return nil, err
		}
		w.Active = active == 1
		w.HasSecret = w.Secret != ""
		webhooks = append(webhooks, w)
	}
	return webhooks, nil
}

func (s *SQLiteStore) GetWebhookByID(ctx context.Context, id string) (*models.Webhook, error) {
	var w models.Webhook
	var active int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, url, secret, events, active, created_at FROM webhooks WHERE id = ?`, id,
	).Scan(&w.ID, &w.UserID, &w.URL, &w.Secret, &w.Events, &active, &w.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	w.Active = active == 1
	w.HasSecret = w.Secret != ""
	return &w, err
}

func (s *SQLiteStore) DeleteWebhook(ctx context.Context, id, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

func (s *SQLiteStore) ToggleWebhook(ctx context.Context, id, userID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE webhooks SET active = CASE WHEN active = 1 THEN 0 ELSE 1 END WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

func (s *SQLiteStore) GetActiveWebhooksByUser(ctx context.Context, userID string) ([]models.Webhook, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, url, secret, events, active, created_at FROM webhooks WHERE user_id = ? AND active = 1`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var webhooks []models.Webhook
	for rows.Next() {
		var w models.Webhook
		var active int
		if err := rows.Scan(&w.ID, &w.UserID, &w.URL, &w.Secret, &w.Events, &active, &w.CreatedAt); err != nil {
			return nil, err
		}
		w.Active = active == 1
		w.HasSecret = w.Secret != ""
		webhooks = append(webhooks, w)
	}
	return webhooks, nil
}

func (s *SQLiteStore) CreateWebhookLog(ctx context.Context, webhookID, emailID string, statusCode int, response string, success bool) error {
	id := uuid.NewString()
	succ := 0
	if success {
		succ = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO webhook_logs (id, webhook_id, email_id, status_code, response, success, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, webhookID, emailID, statusCode, response, succ, time.Now().UTC(),
	)
	return err
}

func (s *SQLiteStore) GetWebhookLogs(ctx context.Context, webhookID string, limit int) ([]models.WebhookLog, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, webhook_id, email_id, status_code, response, success, created_at FROM webhook_logs WHERE webhook_id = ? ORDER BY created_at DESC LIMIT ?`,
		webhookID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []models.WebhookLog
	for rows.Next() {
		var l models.WebhookLog
		var succ int
		if err := rows.Scan(&l.ID, &l.WebhookID, &l.EmailID, &l.StatusCode, &l.Response, &succ, &l.CreatedAt); err != nil {
			return nil, err
		}
		l.Success = succ == 1
		logs = append(logs, l)
	}
	return logs, nil
}
