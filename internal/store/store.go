package store

import (
	"context"
	"fmt"
	"net/mail"

	"github.com/email-sandbox/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgres(ctx context.Context, connStr string) (*PostgresStore, error) {
	cfg, err := pgxpool.ParseConfig(connStr)
	if err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("ping: %w", err)
	}

	return &PostgresStore{pool: pool}, nil
}

func (s *PostgresStore) Close() {
	s.pool.Close()
}

func (s *PostgresStore) Migrate(ctx context.Context) error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			api_key VARCHAR(64) UNIQUE NOT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS mailboxes (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id UUID REFERENCES users(id) ON DELETE CASCADE,
			name VARCHAR(255) NOT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS emails (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			mailbox_id UUID REFERENCES mailboxes(id) ON DELETE CASCADE,
			from_addr TEXT,
			to_addrs TEXT[],
			cc_addrs TEXT[],
			subject TEXT,
			raw_email BYTEA,
			html_body TEXT,
			text_body TEXT,
			received_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS attachments (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			email_id UUID REFERENCES emails(id) ON DELETE CASCADE,
			filename TEXT,
			mime_type TEXT,
			size INTEGER,
			data BYTEA,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_emails_mailbox ON emails(mailbox_id, received_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_mailboxes_user ON mailboxes(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_attachments_email ON attachments(email_id)`,
	}

	for _, q := range queries {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("migration failed: %w\nQuery: %s", err, q)
		}
	}

	// Add columns that may be missing from older schema
	s.pool.Exec(ctx, `ALTER TABLE users ADD COLUMN IF NOT EXISTS username VARCHAR(255) UNIQUE`)
	s.pool.Exec(ctx, `ALTER TABLE users ADD COLUMN IF NOT EXISTS password_hash VARCHAR(255)`)
	s.pool.Exec(ctx, `ALTER TABLE users ADD COLUMN IF NOT EXISTS ttl_hours INTEGER DEFAULT 0`)
	s.pool.Exec(ctx, `ALTER TABLE emails ADD COLUMN IF NOT EXISTS cc_addrs TEXT[]`)
	s.pool.Exec(ctx, `ALTER TABLE emails ADD COLUMN IF NOT EXISTS uid SERIAL`)
	s.pool.Exec(ctx, `ALTER TABLE emails ADD COLUMN IF NOT EXISTS flags TEXT[] NOT NULL DEFAULT '{}'`)
	s.pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_emails_uid ON emails(mailbox_id, uid)`)

	// Best-effort trigram indexes for fast LIKE '%...%' search
	if _, err := s.pool.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_trgm`); err == nil {
		s.pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_emails_subject_trgm ON emails USING gin (LOWER(subject) gin_trgm_ops)`)
		s.pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_emails_from_trgm ON emails USING gin (LOWER(from_addr) gin_trgm_ops)`)
	}

	webhookQueries := []string{
		`CREATE TABLE IF NOT EXISTS webhooks (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id UUID REFERENCES users(id) ON DELETE CASCADE,
			url TEXT NOT NULL,
			secret TEXT NOT NULL DEFAULT '',
			events TEXT NOT NULL DEFAULT 'email.received',
			active BOOLEAN NOT NULL DEFAULT true,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS webhook_logs (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			webhook_id UUID REFERENCES webhooks(id) ON DELETE CASCADE,
			email_id UUID REFERENCES emails(id) ON DELETE CASCADE,
			status_code INTEGER NOT NULL DEFAULT 0,
			response TEXT NOT NULL DEFAULT '',
			success BOOLEAN NOT NULL DEFAULT false,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_webhooks_user ON webhooks(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_webhook_logs_webhook ON webhook_logs(webhook_id, created_at DESC)`,
	}

	for _, q := range webhookQueries {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("webhook migration failed: %w\nQuery: %s", err, q)
		}
	}

	return nil
}

// User operations

func (s *PostgresStore) GetUserByAPIKey(ctx context.Context, apiKey string) (*models.User, error) {
	var u models.User
	err := s.pool.QueryRow(ctx,
		`SELECT id, COALESCE(username, ''), api_key, created_at FROM users WHERE api_key = $1`, apiKey,
	).Scan(&u.ID, &u.Username, &u.APIKey, &u.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &u, err
}

func (s *PostgresStore) GetUserByUsername(ctx context.Context, username string) (*models.User, error) {
	var u models.User
	err := s.pool.QueryRow(ctx,
		`SELECT id, COALESCE(username, ''), COALESCE(password_hash, ''), api_key, COALESCE(ttl_hours, 0), created_at FROM users WHERE username = $1`, username,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.APIKey, &u.TTL, &u.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &u, err
}

func (s *PostgresStore) GetUserByID(ctx context.Context, id string) (*models.User, error) {
	var u models.User
	err := s.pool.QueryRow(ctx,
		`SELECT id, COALESCE(username, ''), api_key, COALESCE(ttl_hours, 0), created_at FROM users WHERE id = $1`, id,
	).Scan(&u.ID, &u.Username, &u.APIKey, &u.TTL, &u.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &u, err
}

func (s *PostgresStore) UpdateTTL(ctx context.Context, userID string, ttlHours int) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE users SET ttl_hours = $1 WHERE id = $2`, ttlHours, userID,
	)
	return err
}

func (s *PostgresStore) PurgeExpiredEmails(ctx context.Context) (int64, error) {
	result, err := s.pool.Exec(ctx,
		`DELETE FROM emails e
		 USING users u, mailboxes m
		 WHERE e.mailbox_id = m.id
		   AND m.user_id = u.id
		   AND u.ttl_hours > 0
		   AND e.received_at < NOW() - (u.ttl_hours || ' hours')::interval`,
	)
	return result.RowsAffected(), err
}

func (s *PostgresStore) CreateUser(ctx context.Context, username, passwordHash, apiKey string) (*models.User, error) {
	var u models.User
	err := s.pool.QueryRow(ctx,
		`INSERT INTO users (username, password_hash, api_key) VALUES ($1, $2, $3) RETURNING id, username, api_key, created_at`,
		username, passwordHash, apiKey,
	).Scan(&u.ID, &u.Username, &u.APIKey, &u.CreatedAt)
	return &u, err
}

// Mailbox operations

func (s *PostgresStore) CreateMailbox(ctx context.Context, userID, name string) (*models.Mailbox, error) {
	var m models.Mailbox
	err := s.pool.QueryRow(ctx,
		`INSERT INTO mailboxes (user_id, name) VALUES ($1, $2) RETURNING id, user_id, name, created_at`,
		userID, name,
	).Scan(&m.ID, &m.UserID, &m.Name, &m.CreatedAt)
	return &m, err
}

func (s *PostgresStore) GetMailboxesByUser(ctx context.Context, userID string) ([]models.Mailbox, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, name, created_at FROM mailboxes WHERE user_id = $1 ORDER BY created_at DESC`, userID,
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

func (s *PostgresStore) GetMailbox(ctx context.Context, id string) (*models.Mailbox, error) {
	var m models.Mailbox
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, name, created_at FROM mailboxes WHERE id = $1`, id,
	).Scan(&m.ID, &m.UserID, &m.Name, &m.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &m, err
}

func (s *PostgresStore) DeleteMailbox(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM emails WHERE mailbox_id = $1`, id)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM mailboxes WHERE id = $1`, id)
	return err
}

// Email operations

func (s *PostgresStore) CreateEmail(ctx context.Context, e *models.Email) error {
	toAddrs := make([]string, len(e.ToAddrs))
	for i, a := range e.ToAddrs {
		toAddrs[i] = a.String()
	}
	ccAddrs := make([]string, len(e.CCAddrs))
	for i, a := range e.CCAddrs {
		ccAddrs[i] = a.String()
	}
	err := s.pool.QueryRow(ctx,
		`INSERT INTO emails (mailbox_id, from_addr, to_addrs, cc_addrs, subject, raw_email, html_body, text_body)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id, received_at`,
		e.MailboxID, e.FromAddr, toAddrs, ccAddrs, e.Subject, e.RawEmail, e.HTMLBody, e.TextBody,
	).Scan(&e.ID, &e.ReceivedAt)
	return err
}

func (s *PostgresStore) GetEmailsByMailbox(ctx context.Context, mailboxID string, limit, offset int) ([]models.Email, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, mailbox_id, from_addr, to_addrs, cc_addrs, subject, COALESCE(flags, '{}'), received_at
		 FROM emails WHERE mailbox_id = $1 ORDER BY received_at DESC LIMIT $2 OFFSET $3`, mailboxID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	emails := make([]models.Email, 0)
	for rows.Next() {
		var e models.Email
		var toAddrs, ccAddrs []string
		if err := rows.Scan(&e.ID, &e.MailboxID, &e.FromAddr, &toAddrs, &ccAddrs, &e.Subject, &e.Flags, &e.ReceivedAt); err != nil {
			return nil, err
		}
		for _, addr := range toAddrs {
			if parsed, err := mail.ParseAddress(addr); err == nil {
				e.ToAddrs = append(e.ToAddrs, *parsed)
			}
		}
		for _, addr := range ccAddrs {
			parsed, err := mail.ParseAddressList(addr)
			if err == nil {
				for _, p := range parsed {
					e.CCAddrs = append(e.CCAddrs, *p)
				}
			}
		}
		emails = append(emails, e)
	}
	return emails, nil
}

func (s *PostgresStore) GetEmail(ctx context.Context, id string) (*models.Email, error) {
	var e models.Email
	var toAddrs, ccAddrs []string
	err := s.pool.QueryRow(ctx,
		`SELECT id, mailbox_id, from_addr, to_addrs, cc_addrs, subject, raw_email, html_body, text_body, COALESCE(flags, '{}'), received_at
		 FROM emails WHERE id = $1`, id,
	).Scan(&e.ID, &e.MailboxID, &e.FromAddr, &toAddrs, &ccAddrs, &e.Subject, &e.RawEmail, &e.HTMLBody, &e.TextBody, &e.Flags, &e.ReceivedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, addr := range toAddrs {
		if parsed, err := mail.ParseAddress(addr); err == nil {
			e.ToAddrs = append(e.ToAddrs, *parsed)
		}
	}
	for _, addr := range ccAddrs {
		parsed, err := mail.ParseAddressList(addr)
		if err == nil {
			for _, p := range parsed {
				e.CCAddrs = append(e.CCAddrs, *p)
			}
		}
	}

	attachments, err := s.GetAttachmentsByEmail(ctx, e.ID)
	if err == nil {
		e.Attachments = attachments
	}

	return &e, nil
}

func (s *PostgresStore) DeleteEmail(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM emails WHERE id = $1`, id)
	return err
}

func (s *PostgresStore) DeleteEmailsBatch(ctx context.Context, userID string, ids []string) (int64, error) {
	result, err := s.pool.Exec(ctx,
		`DELETE FROM emails e
		 USING mailboxes m
		 WHERE e.mailbox_id = m.id
		   AND m.user_id = $1
		   AND e.id = ANY($2::uuid[])`,
		userID, ids,
	)
	return result.RowsAffected(), err
}

func (s *PostgresStore) DeleteAllEmailsInMailbox(ctx context.Context, mailboxID string) (int64, error) {
	result, err := s.pool.Exec(ctx, `DELETE FROM emails WHERE mailbox_id = $1`, mailboxID)
	return result.RowsAffected(), err
}

func (s *PostgresStore) GetMailboxByName(ctx context.Context, userID, name string) (*models.Mailbox, error) {
	var m models.Mailbox
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, name, created_at FROM mailboxes WHERE user_id = $1 AND name = $2`,
		userID, name,
	).Scan(&m.ID, &m.UserID, &m.Name, &m.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &m, err
}

func (s *PostgresStore) FindOrCreateMailbox(ctx context.Context, userID, name string) (*models.Mailbox, error) {
	m, err := s.GetMailboxByName(ctx, userID, name)
	if err != nil {
		return nil, err
	}
	if m != nil {
		return m, nil
	}
	return s.CreateMailbox(ctx, userID, name)
}

func (s *PostgresStore) FindOrCreateUser(ctx context.Context, apiKey string) (*models.User, error) {
	u, err := s.GetUserByAPIKey(ctx, apiKey)
	if err != nil {
		return nil, err
	}
	if u != nil {
		return u, nil
	}
	u, err = s.CreateUser(ctx, "", "", apiKey)
	if err != nil {
		// User might already exist with this API key, try fetching again
		return s.GetUserByAPIKey(ctx, apiKey)
	}
	return u, nil
}

func (s *PostgresStore) GetOrCreateDefaultMailbox(ctx context.Context) (*models.User, *models.Mailbox, error) {
	// Use a default API key
	defaultKey := "default-api-key"
	user, err := s.FindOrCreateUser(ctx, defaultKey)
	if err != nil {
		return nil, nil, err
	}

	mailbox, err := s.FindOrCreateMailbox(ctx, user.ID, "default")
	if err != nil {
		return nil, nil, err
	}

	return user, mailbox, nil
}

func (s *PostgresStore) CreateAttachment(ctx context.Context, a *models.Attachment) error {
	err := s.pool.QueryRow(ctx,
		`INSERT INTO attachments (email_id, filename, mime_type, size, data)
		 VALUES ($1, $2, $3, $4, $5) RETURNING id, created_at`,
		a.EmailID, a.Filename, a.MimeType, a.Size, a.Data,
	).Scan(&a.ID, &a.CreatedAt)
	return err
}

func (s *PostgresStore) GetAttachmentsByEmail(ctx context.Context, emailID string) ([]models.Attachment, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, email_id, filename, mime_type, size, created_at
		 FROM attachments WHERE email_id = $1 ORDER BY created_at`, emailID,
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

func (s *PostgresStore) GetAttachment(ctx context.Context, id string) (*models.Attachment, error) {
	var a models.Attachment
	err := s.pool.QueryRow(ctx,
		`SELECT id, email_id, filename, mime_type, size, data, created_at
		 FROM attachments WHERE id = $1`, id,
	).Scan(&a.ID, &a.EmailID, &a.Filename, &a.MimeType, &a.Size, &a.Data, &a.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &a, err
}

func (s *PostgresStore) SearchEmails(ctx context.Context, userID, query string) ([]models.Email, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT e.id, e.mailbox_id, e.from_addr, e.to_addrs, e.cc_addrs, e.subject, COALESCE(e.flags, '{}'), e.received_at
		 FROM emails e
		 JOIN mailboxes m ON e.mailbox_id = m.id
		 WHERE m.user_id = $1
		   AND (
		    LOWER(e.subject) LIKE '%' || LOWER($2) || '%'
		    OR LOWER(e.from_addr) LIKE '%' || LOWER($2) || '%'
		    OR LOWER(e.text_body) LIKE '%' || LOWER($2) || '%'
		   )
		 ORDER BY e.received_at DESC
		 LIMIT 50`, userID, query,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	emails := make([]models.Email, 0)
	for rows.Next() {
		var e models.Email
		var toAddrs, ccAddrs []string
		if err := rows.Scan(&e.ID, &e.MailboxID, &e.FromAddr, &toAddrs, &ccAddrs, &e.Subject, &e.Flags, &e.ReceivedAt); err != nil {
			return nil, err
		}
		for _, addr := range toAddrs {
			if parsed, err := mail.ParseAddress(addr); err == nil {
				e.ToAddrs = append(e.ToAddrs, *parsed)
			}
		}
		for _, addr := range ccAddrs {
			parsed, err := mail.ParseAddressList(addr)
			if err == nil {
				for _, p := range parsed {
					e.CCAddrs = append(e.CCAddrs, *p)
				}
			}
		}
		emails = append(emails, e)
	}
	return emails, nil
}

func (s *PostgresStore) GetRawEmail(ctx context.Context, id string) ([]byte, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx,
		`SELECT raw_email FROM emails WHERE id = $1`, id,
	).Scan(&raw)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return raw, err
}

type MailboxStats struct {
	NumMessages uint32
	NumUnseen   uint32
	UIDNext     uint32
	TotalSize   int64
}

func (s *PostgresStore) GetMailboxStats(ctx context.Context, mailboxID string) (*MailboxStats, error) {
	var st MailboxStats
	var maxUID int64
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*),
		        COUNT(*) FILTER (WHERE NOT ('\Seen' = ANY(flags))),
		        COALESCE(MAX(uid), 0),
		        COALESCE(SUM(octet_length(raw_email)), 0)
		 FROM emails WHERE mailbox_id = $1`, mailboxID,
	).Scan(&st.NumMessages, &st.NumUnseen, &maxUID, &st.TotalSize)
	if err != nil {
		return nil, err
	}
	st.UIDNext = uint32(maxUID) + 1
	return &st, nil
}

// IMAP helpers

func (s *PostgresStore) GetEmailsByMailboxWithRaw(ctx context.Context, mailboxID string) ([]models.Email, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, uid, mailbox_id, from_addr, to_addrs, cc_addrs, subject, raw_email, flags, received_at
		 FROM emails WHERE mailbox_id = $1 ORDER BY uid ASC`, mailboxID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var emails []models.Email
	for rows.Next() {
		var e models.Email
		var toAddrs, ccAddrs []string
		if err := rows.Scan(&e.ID, &e.UID, &e.MailboxID, &e.FromAddr, &toAddrs, &ccAddrs, &e.Subject, &e.RawEmail, &e.Flags, &e.ReceivedAt); err != nil {
			return nil, err
		}
		for _, addr := range toAddrs {
			if parsed, err := mail.ParseAddress(addr); err == nil {
				e.ToAddrs = append(e.ToAddrs, *parsed)
			}
		}
		for _, addr := range ccAddrs {
			if parsed, err := mail.ParseAddressList(addr); err == nil {
				for _, p := range parsed {
					e.CCAddrs = append(e.CCAddrs, *p)
				}
			}
		}
		emails = append(emails, e)
	}
	return emails, nil
}

func (s *PostgresStore) RenameMailbox(ctx context.Context, userID, oldName, newName string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE mailboxes SET name = $1 WHERE user_id = $2 AND name = $3`,
		newName, userID, oldName,
	)
	return err
}

func (s *PostgresStore) UpdateEmailFlags(ctx context.Context, emailID string, flags []string) error {
	if flags == nil {
		flags = []string{}
	}
	_, err := s.pool.Exec(ctx, `UPDATE emails SET flags = $1 WHERE id = $2`, flags, emailID)
	return err
}

func (s *PostgresStore) CopyEmailToMailbox(ctx context.Context, emailID, targetMailboxID string) (uint32, error) {
	var uid uint32
	err := s.pool.QueryRow(ctx,
		`INSERT INTO emails (mailbox_id, from_addr, to_addrs, cc_addrs, subject, raw_email, html_body, text_body, received_at)
		 SELECT $1, from_addr, to_addrs, cc_addrs, subject, raw_email, html_body, text_body, received_at
		 FROM emails WHERE id = $2
		 RETURNING uid`,
		targetMailboxID, emailID,
	).Scan(&uid)
	return uid, err
}

// Webhook operations

func (s *PostgresStore) CreateWebhook(ctx context.Context, userID, url, secret, events string) (*models.Webhook, error) {
	var w models.Webhook
	err := s.pool.QueryRow(ctx,
		`INSERT INTO webhooks (user_id, url, secret, events) VALUES ($1, $2, $3, $4) RETURNING id, user_id, url, secret, events, active, created_at`,
		userID, url, secret, events,
	).Scan(&w.ID, &w.UserID, &w.URL, &w.Secret, &w.Events, &w.Active, &w.CreatedAt)
	w.HasSecret = w.Secret != ""
	return &w, err
}

func (s *PostgresStore) GetWebhooksByUser(ctx context.Context, userID string) ([]models.Webhook, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, url, secret, events, active, created_at FROM webhooks WHERE user_id = $1 ORDER BY created_at DESC`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var webhooks []models.Webhook
	for rows.Next() {
		var w models.Webhook
		if err := rows.Scan(&w.ID, &w.UserID, &w.URL, &w.Secret, &w.Events, &w.Active, &w.CreatedAt); err != nil {
			return nil, err
		}
		w.HasSecret = w.Secret != ""
		webhooks = append(webhooks, w)
	}
	return webhooks, nil
}

func (s *PostgresStore) GetWebhookByID(ctx context.Context, id string) (*models.Webhook, error) {
	var w models.Webhook
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, url, secret, events, active, created_at FROM webhooks WHERE id = $1`, id,
	).Scan(&w.ID, &w.UserID, &w.URL, &w.Secret, &w.Events, &w.Active, &w.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	w.HasSecret = w.Secret != ""
	return &w, err
}

func (s *PostgresStore) DeleteWebhook(ctx context.Context, id, userID string) error {
	_, err := s.pool.Exec(ctx,
		`DELETE FROM webhooks WHERE id = $1 AND user_id = $2`, id, userID,
	)
	return err
}

func (s *PostgresStore) ToggleWebhook(ctx context.Context, id, userID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE webhooks SET active = NOT active WHERE id = $1 AND user_id = $2`, id, userID,
	)
	return err
}

func (s *PostgresStore) GetActiveWebhooksByUser(ctx context.Context, userID string) ([]models.Webhook, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, url, secret, events, active, created_at FROM webhooks WHERE user_id = $1 AND active = true`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var webhooks []models.Webhook
	for rows.Next() {
		var w models.Webhook
		if err := rows.Scan(&w.ID, &w.UserID, &w.URL, &w.Secret, &w.Events, &w.Active, &w.CreatedAt); err != nil {
			return nil, err
		}
		w.HasSecret = w.Secret != ""
		webhooks = append(webhooks, w)
	}
	return webhooks, nil
}

func (s *PostgresStore) CreateWebhookLog(ctx context.Context, webhookID, emailID string, statusCode int, response string, success bool) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO webhook_logs (webhook_id, email_id, status_code, response, success) VALUES ($1, $2, $3, $4, $5)`,
		webhookID, emailID, statusCode, response, success,
	)
	return err
}

func (s *PostgresStore) GetWebhookLogs(ctx context.Context, webhookID string, limit int) ([]models.WebhookLog, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, webhook_id, email_id, status_code, response, success, created_at FROM webhook_logs WHERE webhook_id = $1 ORDER BY created_at DESC LIMIT $2`, webhookID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []models.WebhookLog
	for rows.Next() {
		var l models.WebhookLog
		if err := rows.Scan(&l.ID, &l.WebhookID, &l.EmailID, &l.StatusCode, &l.Response, &l.Success, &l.CreatedAt); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	return logs, nil
}
