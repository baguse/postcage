package smtp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/mail"
	"strings"

	"github.com/email-sandbox/internal/logstream"
	"github.com/email-sandbox/internal/mailparser"
	"github.com/email-sandbox/internal/models"
	"github.com/email-sandbox/internal/store"
	"github.com/email-sandbox/internal/webhook"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"golang.org/x/crypto/bcrypt"
)

type Backend struct {
	store       *store.Store
	broadcaster *logstream.Broadcaster
	dispatcher  *webhook.Dispatcher
}

var _ smtp.AuthSession = (*Session)(nil)

func NewBackend(s *store.Store, b *logstream.Broadcaster, d *webhook.Dispatcher) *Backend {
	return &Backend{store: s, broadcaster: b, dispatcher: d}
}

func (bkd *Backend) NewSession(_ *smtp.Conn) (smtp.Session, error) {
	s := &Session{store: bkd.store, broadcaster: bkd.broadcaster, dispatcher: bkd.dispatcher}
	_, isAuth := interface{}(s).(smtp.AuthSession)
	log.Printf("NewSession called, implements AuthSession: %v", isAuth)
	return s, nil
}

type Session struct {
	store       *store.Store
	broadcaster *logstream.Broadcaster
	dispatcher  *webhook.Dispatcher
	from        string
	to          []string
	user        *models.User
}

func (s *Session) AuthPlain(username, password string) error {
	ctx := context.Background()
	user, err := s.store.GetUserByUsername(ctx, username)
	if (err != nil || user == nil) && strings.Contains(username, "@") {
		localPart := strings.SplitN(username, "@", 2)[0]
		user, err = s.store.GetUserByUsername(ctx, localPart)
	}
	if err != nil || user == nil {
		return fmt.Errorf("authentication failed")
	}

	if err := comparePassword(user.PasswordHash, password); err != nil {
		return fmt.Errorf("authentication failed")
	}

	s.user = user
	log.Printf("SMTP Auth: %s (user_id=%s)", user.Username, user.ID)
	if s.broadcaster != nil {
		s.broadcaster.LogForUser(user.ID, "auth", fmt.Sprintf("User authenticated: %s", user.Username), "")
	}
	return nil
}

func (s *Session) AuthMechanisms() []string {
	return []string{"PLAIN"}
}

func (s *Session) Auth(mechanism string) (sasl.Server, error) {
	switch mechanism {
	case "PLAIN":
		return sasl.NewPlainServer(func(identity, username, password string) error {
			return s.AuthPlain(username, password)
		}), nil
	default:
		return nil, fmt.Errorf("unsupported mechanism: %s", mechanism)
	}
}

func (s *Session) Mail(from string, opts *smtp.MailOptions) error {
	s.from = from
	log.Printf("SMTP Mail from: %s", from)
	return nil
}

func (s *Session) Rcpt(to string, opts *smtp.RcptOptions) error {
	s.to = append(s.to, to)
	log.Printf("SMTP Rcpt to: %s", to)
	return nil
}

func (s *Session) Data(r io.Reader) error {
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		return fmt.Errorf("reading data: %w", err)
	}

	rawEmail := buf.Bytes()

	// Parse the email
	parsed, err := mailparser.Parse(rawEmail)
	if err != nil {
		log.Printf("Failed to parse email: %v", err)
		parsed = &mailparser.ParsedEmail{
			Raw: rawEmail,
		}
	}

	ctx := context.Background()

	// Parse To addresses from email header (not SMTP envelope which includes all recipients)
	var toAddrs []mail.Address
	for _, to := range parsed.To {
		addrs, err := mail.ParseAddressList(to)
		if err == nil {
			for _, a := range addrs {
				toAddrs = append(toAddrs, *a)
			}
		}
	}
	if len(toAddrs) == 0 {
		for _, to := range s.to {
			if addr, err := mail.ParseAddress(to); err == nil {
				toAddrs = append(toAddrs, *addr)
			}
		}
	}

	// Parse CC addresses
	var ccAddrs []mail.Address
	for _, cc := range parsed.CC {
		addrs, err := mail.ParseAddressList(cc)
		if err == nil {
			for _, a := range addrs {
				ccAddrs = append(ccAddrs, *a)
			}
		}
	}

	recipients := s.to
	if len(recipients) == 0 {
		recipients = []string{""}
	}

	seenMailboxes := make(map[string]bool)
	for _, rcpt := range recipients {
		user, mailbox := s.resolveTargetMailbox(ctx, rcpt)
		if mailbox == nil {
			log.Printf("ERROR: No mailbox found for user=%v to=%v", user, rcpt)
			return fmt.Errorf("failed to find or create mailbox")
		}
		if seenMailboxes[mailbox.ID] {
			continue
		}
		seenMailboxes[mailbox.ID] = true

		email := &models.Email{
			MailboxID: mailbox.ID,
			FromAddr:  s.from,
			ToAddrs:   toAddrs,
			CCAddrs:   ccAddrs,
			Subject:   parsed.Subject,
			RawEmail:  rawEmail,
			HTMLBody:  parsed.HTMLBody,
			TextBody:  parsed.TextBody,
		}

		if err := s.store.CreateEmail(ctx, email); err != nil {
			return fmt.Errorf("storing email: %w", err)
		}

		for _, att := range parsed.Attachments {
			attachment := &models.Attachment{
				EmailID:  email.ID,
				Filename: att.Filename,
				MimeType: att.MimeType,
				Size:     att.Size,
				Data:     att.Data,
			}
			if err := s.store.CreateAttachment(ctx, attachment); err != nil {
				log.Printf("Failed to store attachment: %v", err)
			}
		}

		username := "anonymous"
		if user != nil {
			username = user.Username
		}

		log.Printf("✉ Email received!")
		log.Printf("   User:     %s", username)
		log.Printf("   Subject:  %s", email.Subject)
		log.Printf("   From:     %s", s.from)
		log.Printf("   To:       %v", s.to)
		if len(parsed.CC) > 0 {
			log.Printf("   CC:       %v", parsed.CC)
		}
		if len(parsed.Attachments) > 0 {
			log.Printf("   Attach:   %d file(s)", len(parsed.Attachments))
		}
		log.Printf("   Preview:  http://localhost:8080/#email=%s", email.ID)

		if s.broadcaster != nil {
			details := fmt.Sprintf("From: %s\nTo: %v\nSubject: %s", s.from, s.to, email.Subject)
			if len(parsed.Attachments) > 0 {
				details += fmt.Sprintf("\nAttachments: %d file(s)", len(parsed.Attachments))
			}
			s.broadcaster.LogForUser(mailbox.UserID, "email", fmt.Sprintf("Email received from %s", username), details)
		}

		if s.dispatcher != nil && mailbox.UserID != "" {
			s.dispatcher.Dispatch(mailbox.UserID, *email)
		}
	}
	return nil
}

func (s *Session) resolveTargetMailbox(ctx context.Context, rcpt string) (*models.User, *models.Mailbox) {
	var user *models.User
	mailboxName := "inbox"

	localPart := ""
	if rcpt != "" {
		if parts := strings.SplitN(rcpt, "@", 2); len(parts) == 2 {
			localPart = parts[0]
		}
	}

	if localPart != "" {
		if dotIdx := strings.Index(localPart, "."); dotIdx > 0 {
			mailboxName = localPart[:dotIdx]
			username := localPart[dotIdx+1:]
			user, _ = s.store.GetUserByUsername(ctx, username)
		} else if s.user != nil {
			user = s.user
		} else {
			user, _ = s.store.GetUserByUsername(ctx, localPart)
		}
	} else if s.user != nil {
		user = s.user
	}

	var mailbox *models.Mailbox
	if user != nil {
		mailbox, _ = s.store.FindOrCreateMailbox(ctx, user.ID, mailboxName)
	}
	if mailbox == nil {
		_, mailbox, _ = s.store.GetOrCreateDefaultMailbox(ctx)
	}
	return user, mailbox
}

func (s *Session) Reset() {
	s.from = ""
	s.to = nil
}

func (s *Session) Logout() error {
	return nil
}

func comparePassword(hash, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}
