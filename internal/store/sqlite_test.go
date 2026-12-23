package store

import (
	"context"
	"net/mail"
	"testing"
	"time"

	"github.com/email-sandbox/internal/models"
)

func TestSQLiteStoreEndToEnd(t *testing.T) {
	ctx := context.Background()
	s, err := New(ctx, ":memory:")
	if err != nil {
		t.Fatalf("New(:memory:): %v", err)
	}
	defer s.Close()

	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	// User
	u, err := s.CreateUser(ctx, "alice", "hash", "key-1")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	gotU, err := s.GetUserByAPIKey(ctx, "key-1")
	if err != nil || gotU == nil || gotU.Username != "alice" {
		t.Fatalf("GetUserByAPIKey = %+v, err=%v", gotU, err)
	}

	// Mailbox
	mb, err := s.FindOrCreateMailbox(ctx, u.ID, "inbox")
	if err != nil {
		t.Fatalf("FindOrCreateMailbox: %v", err)
	}

	// Email + Attachment
	email := &models.Email{
		MailboxID: mb.ID,
		FromAddr:  "sender@example.com",
		ToAddrs:   []mail.Address{{Address: "alice@sandbox.local"}},
		Subject:   "SQLite Test",
		RawEmail:  []byte("Subject: SQLite Test\r\n\r\nBody"),
		HTMLBody:  "<p>Body</p>",
		TextBody:  "Body",
	}
	if err := s.CreateEmail(ctx, email); err != nil {
		t.Fatalf("CreateEmail: %v", err)
	}
	if email.UID != 1 {
		t.Fatalf("UID = %d, want 1", email.UID)
	}

	// Stats before \Seen
	stats, err := s.GetMailboxStats(ctx, mb.ID)
	if err != nil || stats.NumMessages != 1 || stats.NumUnseen != 1 {
		t.Fatalf("GetMailboxStats = %+v, err=%v", stats, err)
	}

	// Mark \Seen
	if err := s.UpdateEmailFlags(ctx, email.ID, []string{`\Seen`}); err != nil {
		t.Fatalf("UpdateEmailFlags: %v", err)
	}
	stats, _ = s.GetMailboxStats(ctx, mb.ID)
	if stats.NumUnseen != 0 {
		t.Fatalf("NumUnseen after Seen = %d, want 0", stats.NumUnseen)
	}

	// Search
	found, err := s.SearchEmails(ctx, u.ID, "sqlite")
	if err != nil || len(found) != 1 {
		t.Fatalf("SearchEmails = %d, err=%v", len(found), err)
	}

	// Webhook
	wh, err := s.CreateWebhook(ctx, u.ID, "https://example.com/hook", "sec", "email.received")
	if err != nil || !wh.HasSecret || !wh.Active {
		t.Fatalf("CreateWebhook = %+v, err=%v", wh, err)
	}
	if err := s.CreateWebhookLog(ctx, wh.ID, email.ID, 200, "ok", true); err != nil {
		t.Fatalf("CreateWebhookLog: %v", err)
	}
	logs, err := s.GetWebhookLogs(ctx, wh.ID, 10)
	if err != nil || len(logs) != 1 || !logs[0].Success {
		t.Fatalf("GetWebhookLogs = %+v, err=%v", logs, err)
	}

	// TTL Purge
	_ = s.UpdateTTL(ctx, u.ID, 1)
	oldEmail := &models.Email{
		MailboxID:  mb.ID,
		FromAddr:   "old@example.com",
		Subject:    "Expired",
		RawEmail:   []byte("old"),
		ReceivedAt: time.Now().UTC().Add(-2 * time.Hour),
	}
	if err := s.CreateEmail(ctx, oldEmail); err != nil {
		t.Fatalf("CreateEmail old: %v", err)
	}
	purged, err := s.PurgeExpiredEmails(ctx)
	if err != nil || purged != 1 {
		t.Fatalf("PurgeExpiredEmails = %d, err=%v", purged, err)
	}

	// Batch Delete
	deleted, err := s.DeleteEmailsBatch(ctx, u.ID, []string{email.ID})
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteEmailsBatch = %d, err=%v", deleted, err)
	}
}
