package store

import (
	"context"
	"strings"

	"github.com/email-sandbox/internal/models"
)

type Store interface {
	Close()
	Migrate(ctx context.Context) error

	// Users
	GetUserByAPIKey(ctx context.Context, apiKey string) (*models.User, error)
	GetUserByUsername(ctx context.Context, username string) (*models.User, error)
	GetUserByID(ctx context.Context, id string) (*models.User, error)
	UpdateTTL(ctx context.Context, userID string, ttlHours int) error
	PurgeExpiredEmails(ctx context.Context) (int64, error)
	CreateUser(ctx context.Context, username, passwordHash, apiKey string) (*models.User, error)
	FindOrCreateUser(ctx context.Context, apiKey string) (*models.User, error)

	// Mailboxes
	CreateMailbox(ctx context.Context, userID, name string) (*models.Mailbox, error)
	GetMailboxesByUser(ctx context.Context, userID string) ([]models.Mailbox, error)
	GetMailbox(ctx context.Context, id string) (*models.Mailbox, error)
	DeleteMailbox(ctx context.Context, id string) error
	GetMailboxByName(ctx context.Context, userID, name string) (*models.Mailbox, error)
	FindOrCreateMailbox(ctx context.Context, userID, name string) (*models.Mailbox, error)
	GetOrCreateDefaultMailbox(ctx context.Context) (*models.User, *models.Mailbox, error)
	GetMailboxStats(ctx context.Context, mailboxID string) (*MailboxStats, error)
	RenameMailbox(ctx context.Context, userID, oldName, newName string) error

	// Emails
	CreateEmail(ctx context.Context, e *models.Email) error
	GetEmailsByMailbox(ctx context.Context, mailboxID string, limit, offset int) ([]models.Email, error)
	GetEmail(ctx context.Context, id string) (*models.Email, error)
	DeleteEmail(ctx context.Context, id string) error
	DeleteEmailsBatch(ctx context.Context, userID string, ids []string) (int64, error)
	DeleteAllEmailsInMailbox(ctx context.Context, mailboxID string) (int64, error)
	GetRawEmail(ctx context.Context, id string) ([]byte, error)
	SearchEmails(ctx context.Context, userID, query string) ([]models.Email, error)
	GetEmailsByMailboxWithRaw(ctx context.Context, mailboxID string) ([]models.Email, error)
	UpdateEmailFlags(ctx context.Context, emailID string, flags []string) error
	CopyEmailToMailbox(ctx context.Context, emailID, targetMailboxID string) (uint32, error)

	// Attachments
	CreateAttachment(ctx context.Context, a *models.Attachment) error
	GetAttachmentsByEmail(ctx context.Context, emailID string) ([]models.Attachment, error)
	GetAttachment(ctx context.Context, id string) (*models.Attachment, error)

	// Webhooks
	CreateWebhook(ctx context.Context, userID, url, secret, events string) (*models.Webhook, error)
	GetWebhooksByUser(ctx context.Context, userID string) ([]models.Webhook, error)
	GetWebhookByID(ctx context.Context, id string) (*models.Webhook, error)
	DeleteWebhook(ctx context.Context, id, userID string) error
	ToggleWebhook(ctx context.Context, id, userID string) error
	GetActiveWebhooksByUser(ctx context.Context, userID string) ([]models.Webhook, error)
	CreateWebhookLog(ctx context.Context, webhookID, emailID string, statusCode int, response string, success bool) error
	GetWebhookLogs(ctx context.Context, webhookID string, limit int) ([]models.WebhookLog, error)
}

func New(ctx context.Context, connStr string) (Store, error) {
	if strings.HasPrefix(connStr, "postgres://") || strings.HasPrefix(connStr, "postgresql://") {
		return NewPostgres(ctx, connStr)
	}
	return NewSQLite(ctx, connStr)
}
