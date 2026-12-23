package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/postcage/internal/models"
	"github.com/postcage/internal/store"
)

var urlPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)

type EmailSummary struct {
	ID         string    `json:"id"`
	MailboxID  string    `json:"mailbox_id"`
	From       string    `json:"from"`
	To         []string  `json:"to"`
	Subject    string    `json:"subject"`
	Unread     bool      `json:"unread"`
	ReceivedAt time.Time `json:"received_at"`
}

type EmailDetail struct {
	ID          string              `json:"id"`
	MailboxID   string              `json:"mailbox_id"`
	From        string              `json:"from"`
	To          []string            `json:"to"`
	CC          []string            `json:"cc,omitempty"`
	Subject     string              `json:"subject"`
	TextBody    string              `json:"text_body,omitempty"`
	HTMLBody    string              `json:"html_body,omitempty"`
	Links       []string            `json:"links,omitempty"`
	Attachments []models.Attachment `json:"attachments,omitempty"`
	Unread      bool                `json:"unread"`
	ReceivedAt  time.Time           `json:"received_at"`
}

func NewHTTPHandler(st store.Store) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		userID := r.Header.Get("X-User-ID")
		if userID == "" {
			return nil
		}
		return NewServer(st, userID)
	}, nil)
}

func NewServer(st store.Store, userID string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "postcage",
		Version: "0.1.2",
	}, nil)

	type emptyInput struct{}
	type listMailboxesOutput struct {
		Mailboxes []models.Mailbox `json:"mailboxes"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_mailboxes",
		Description: "List all email mailboxes for the authenticated Postcage user.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, listMailboxesOutput, error) {
		mbs, err := st.GetMailboxesByUser(ctx, userID)
		if err != nil {
			return nil, listMailboxesOutput{}, err
		}
		return nil, listMailboxesOutput{Mailboxes: mbs}, nil
	})

	type listEmailsInput struct {
		Mailbox string `json:"mailbox,omitempty" jsonschema:"Mailbox name (e.g. inbox) or UUID. Defaults to inbox."`
		Limit   int    `json:"limit,omitempty" jsonschema:"Max emails to return (default 20, max 100)."`
		Offset  int    `json:"offset,omitempty" jsonschema:"Pagination offset (default 0)."`
	}
	type listEmailsOutput struct {
		Mailbox string         `json:"mailbox"`
		Emails  []EmailSummary `json:"emails"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_emails",
		Description: "List recent emails in a Postcage mailbox.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listEmailsInput) (*mcp.CallToolResult, listEmailsOutput, error) {
		mb, err := resolveUserMailbox(ctx, st, userID, in.Mailbox)
		if err != nil {
			return nil, listEmailsOutput{}, err
		}
		limit := in.Limit
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		emails, err := st.GetEmailsByMailbox(ctx, mb.ID, limit, in.Offset)
		if err != nil {
			return nil, listEmailsOutput{}, err
		}
		return nil, listEmailsOutput{
			Mailbox: mb.Name,
			Emails:  toSummaries(emails),
		}, nil
	})

	type getEmailInput struct {
		EmailID  string `json:"email_id" jsonschema:"UUID of the email to read."`
		MarkRead bool   `json:"mark_read,omitempty" jsonschema:"If true, mark the email as read (\\Seen)."`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_email",
		Description: "Read the full content, headers, attachments, and extracted links of an email.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getEmailInput) (*mcp.CallToolResult, EmailDetail, error) {
		email, err := getOwnedEmail(ctx, st, userID, in.EmailID)
		if err != nil {
			return nil, EmailDetail{}, err
		}
		if in.MarkRead && !slices.Contains(email.Flags, `\Seen`) {
			updated := append(slices.Clone(email.Flags), `\Seen`)
			if err := st.UpdateEmailFlags(ctx, email.ID, updated); err == nil {
				email.Flags = updated
			}
		}
		return nil, toDetail(email), nil
	})

	type waitForEmailInput struct {
		Mailbox         string `json:"mailbox,omitempty" jsonschema:"Mailbox name or ID (default inbox)."`
		To              string `json:"to,omitempty" jsonschema:"Substring to match against recipient addresses."`
		SubjectContains string `json:"subject_contains,omitempty" jsonschema:"Case-insensitive substring to match against the email subject."`
		TimeoutSeconds  int    `json:"timeout_seconds,omitempty" jsonschema:"Seconds to wait for a matching email (default 15, max 60)."`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "wait_for_email",
		Description: "Wait for an incoming email matching optional recipient/subject filters and return its full content and links.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in waitForEmailInput) (*mcp.CallToolResult, EmailDetail, error) {
		timeout := in.TimeoutSeconds
		if timeout <= 0 {
			timeout = 15
		} else if timeout > 60 {
			timeout = 60
		}
		deadline := time.Now().Add(time.Duration(timeout) * time.Second)

		for {
			mb, err := resolveUserMailbox(ctx, st, userID, in.Mailbox)
			if err == nil {
				emails, err := st.GetEmailsByMailbox(ctx, mb.ID, 25, 0)
				if err == nil {
					for _, summary := range emails {
						if matchesFilter(summary, in.To, in.SubjectContains) {
							full, err := st.GetEmail(ctx, summary.ID)
							if err == nil && full != nil {
								return nil, toDetail(full), nil
							}
						}
					}
				}
			}

			if time.Now().After(deadline) {
				return nil, EmailDetail{}, fmt.Errorf("timed out after %ds waiting for matching email", timeout)
			}

			select {
			case <-ctx.Done():
				return nil, EmailDetail{}, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
	})

	type searchEmailsInput struct {
		Query string `json:"query" jsonschema:"Search text to match against subject, sender, or body."`
	}
	type searchEmailsOutput struct {
		Emails []EmailSummary `json:"emails"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_emails",
		Description: "Search emails across all mailboxes by subject, sender, or plain-text body.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in searchEmailsInput) (*mcp.CallToolResult, searchEmailsOutput, error) {
		emails, err := st.SearchEmails(ctx, userID, in.Query)
		if err != nil {
			return nil, searchEmailsOutput{}, err
		}
		return nil, searchEmailsOutput{Emails: toSummaries(emails)}, nil
	})

	type deleteEmailInput struct {
		EmailID string `json:"email_id" jsonschema:"UUID of the email to delete."`
	}
	type statusOutput struct {
		Status  string `json:"status"`
		Deleted int64  `json:"deleted,omitempty"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_email",
		Description: "Delete a single email by ID.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deleteEmailInput) (*mcp.CallToolResult, statusOutput, error) {
		if _, err := getOwnedEmail(ctx, st, userID, in.EmailID); err != nil {
			return nil, statusOutput{}, err
		}
		if err := st.DeleteEmail(ctx, in.EmailID); err != nil {
			return nil, statusOutput{}, err
		}
		return nil, statusOutput{Status: "deleted", Deleted: 1}, nil
	})

	type purgeMailboxInput struct {
		Mailbox string `json:"mailbox,omitempty" jsonschema:"Mailbox name or ID to purge (default inbox)."`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "purge_mailbox",
		Description: "Delete all emails in a mailbox (useful for cleaning up before/after tests).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in purgeMailboxInput) (*mcp.CallToolResult, statusOutput, error) {
		mb, err := resolveUserMailbox(ctx, st, userID, in.Mailbox)
		if err != nil {
			return nil, statusOutput{}, err
		}
		count, err := st.DeleteAllEmailsInMailbox(ctx, mb.ID)
		if err != nil {
			return nil, statusOutput{}, err
		}
		return nil, statusOutput{Status: "purged", Deleted: count}, nil
	})

	return srv
}

func resolveUserMailbox(ctx context.Context, st store.Store, userID, mailbox string) (*models.Mailbox, error) {
	if mailbox == "" {
		mailbox = "inbox"
	}
	if mb, err := st.GetMailbox(ctx, mailbox); err == nil && mb != nil {
		if mb.UserID != userID {
			return nil, fmt.Errorf("forbidden")
		}
		return mb, nil
	}
	if mb, err := st.GetMailboxByName(ctx, userID, mailbox); err == nil && mb != nil {
		return mb, nil
	}
	if strings.EqualFold(mailbox, "inbox") {
		if mb, err := st.GetMailboxByName(ctx, userID, "default"); err == nil && mb != nil {
			return mb, nil
		}
	}
	mbs, err := st.GetMailboxesByUser(ctx, userID)
	if err == nil && len(mbs) > 0 && mailbox == "inbox" {
		return &mbs[0], nil
	}
	return nil, fmt.Errorf("mailbox %q not found", mailbox)
}

func getOwnedEmail(ctx context.Context, st store.Store, userID, emailID string) (*models.Email, error) {
	email, err := st.GetEmail(ctx, emailID)
	if err != nil {
		return nil, err
	}
	if email == nil {
		return nil, fmt.Errorf("email not found")
	}
	mb, err := st.GetMailbox(ctx, email.MailboxID)
	if err != nil {
		return nil, err
	}
	if mb == nil || mb.UserID != userID {
		return nil, fmt.Errorf("forbidden")
	}
	return email, nil
}

func matchesFilter(e models.Email, toFilter, subjectFilter string) bool {
	if subjectFilter != "" && !strings.Contains(strings.ToLower(e.Subject), strings.ToLower(subjectFilter)) {
		return false
	}
	if toFilter != "" {
		needle := strings.ToLower(toFilter)
		matched := false
		for _, a := range e.ToAddrs {
			if strings.Contains(strings.ToLower(a.Address), needle) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func toSummaries(emails []models.Email) []EmailSummary {
	out := make([]EmailSummary, 0, len(emails))
	for _, e := range emails {
		to := make([]string, 0, len(e.ToAddrs))
		for _, a := range e.ToAddrs {
			to = append(to, a.Address)
		}
		out = append(out, EmailSummary{
			ID:         e.ID,
			MailboxID:  e.MailboxID,
			From:       e.FromAddr,
			To:         to,
			Subject:    e.Subject,
			Unread:     !slices.Contains(e.Flags, `\Seen`),
			ReceivedAt: e.ReceivedAt,
		})
	}
	return out
}

func toDetail(e *models.Email) EmailDetail {
	to := make([]string, 0, len(e.ToAddrs))
	for _, a := range e.ToAddrs {
		to = append(to, a.Address)
	}
	cc := make([]string, 0, len(e.CCAddrs))
	for _, a := range e.CCAddrs {
		cc = append(cc, a.Address)
	}
	return EmailDetail{
		ID:          e.ID,
		MailboxID:   e.MailboxID,
		From:        e.FromAddr,
		To:          to,
		CC:          cc,
		Subject:     e.Subject,
		TextBody:    e.TextBody,
		HTMLBody:    e.HTMLBody,
		Links:       extractLinks(e.HTMLBody, e.TextBody),
		Attachments: e.Attachments,
		Unread:      !slices.Contains(e.Flags, `\Seen`),
		ReceivedAt:  e.ReceivedAt,
	}
}

func extractLinks(htmlBody, textBody string) []string {
	seen := make(map[string]bool)
	var links []string
	for _, src := range []string{htmlBody, textBody} {
		for _, match := range urlPattern.FindAllString(src, -1) {
			if !seen[match] {
				seen[match] = true
				links = append(links, match)
			}
		}
	}
	return links
}
