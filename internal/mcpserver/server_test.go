package mcpserver

import (
	"context"
	"encoding/json"
	"net/mail"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/postcage/internal/models"
	"github.com/postcage/internal/store"
)

func TestMCPToolsEndToEnd(t *testing.T) {
	ctx := context.Background()
	st, err := store.New(ctx, ":memory:")
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	user, err := st.CreateUser(ctx, "alice", "hash", "test-key")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	mb, err := st.FindOrCreateMailbox(ctx, user.ID, "inbox")
	if err != nil {
		t.Fatalf("FindOrCreateMailbox: %v", err)
	}

	email := &models.Email{
		MailboxID: mb.ID,
		FromAddr:  "noreply@app.local",
		ToAddrs:   []mail.Address{{Address: "alice@sandbox.local"}},
		Subject:   "Verify your account",
		RawEmail:  []byte("Subject: Verify your account\r\n\r\nClick https://app.local/verify?token=abc123"),
		HTMLBody:  `<p>Click <a href="https://app.local/verify?token=abc123">Verify</a></p>`,
		TextBody:  "Click https://app.local/verify?token=abc123",
	}
	if err := st.CreateEmail(ctx, email); err != nil {
		t.Fatalf("CreateEmail: %v", err)
	}

	server := NewServer(st, user.ID)
	t1, t2 := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	defer serverSession.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1.0"}, nil)
	clientSession, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer clientSession.Close()

	// 1. list_emails
	res, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_emails",
		Arguments: map[string]any{"mailbox": "inbox"},
	})
	if err != nil || res.IsError {
		t.Fatalf("list_emails failed: err=%v res=%+v", err, res)
	}

	// 2. get_email with mark_read
	res, err = clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_email",
		Arguments: map[string]any{"email_id": email.ID, "mark_read": true},
	})
	if err != nil || res.IsError {
		t.Fatalf("get_email failed: err=%v res=%+v", err, res)
	}
	rawJSON, _ := json.Marshal(res.StructuredContent)
	var detail EmailDetail
	if err := json.Unmarshal(rawJSON, &detail); err != nil {
		t.Fatalf("unmarshal EmailDetail: %v", err)
	}
	if detail.Unread {
		t.Fatal("expected Unread=false after mark_read=true")
	}
	if len(detail.Links) != 1 || detail.Links[0] != "https://app.local/verify?token=abc123" {
		t.Fatalf("Links = %v, want [https://app.local/verify?token=abc123]", detail.Links)
	}

	// 3. wait_for_email
	res, err = clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "wait_for_email",
		Arguments: map[string]any{
			"to":               "alice",
			"subject_contains": "verify",
			"timeout_seconds":  2,
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("wait_for_email failed: err=%v res=%+v", err, res)
	}

	// 4. purge_mailbox
	res, err = clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "purge_mailbox",
		Arguments: map[string]any{"mailbox": "inbox"},
	})
	if err != nil || res.IsError {
		t.Fatalf("purge_mailbox failed: err=%v res=%+v", err, res)
	}
}
