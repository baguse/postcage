package models

import (
	"net/mail"
	"time"
)

type User struct {
	ID           string        `json:"id" db:"id"`
	Username     string        `json:"username" db:"username"`
	PasswordHash string        `json:"-" db:"password_hash"`
	APIKey       string        `json:"api_key,omitempty" db:"api_key"`
	TTL          time.Duration `json:"ttl" db:"ttl_hours"`
	CreatedAt    time.Time     `json:"created_at" db:"created_at"`
}

type Mailbox struct {
	ID        string    `json:"id" db:"id"`
	UserID    string    `json:"user_id" db:"user_id"`
	Name      string    `json:"name" db:"name"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

type Email struct {
	ID          string         `json:"id" db:"id"`
	UID         uint32         `json:"uid,omitempty" db:"uid"`
	MailboxID   string         `json:"mailbox_id" db:"mailbox_id"`
	FromAddr   string         `json:"from" db:"from_addr"`
	ToAddrs    []mail.Address `json:"to" db:"to_addrs"`
	CCAddrs    []mail.Address `json:"cc,omitempty"`
	Subject    string         `json:"subject" db:"subject"`
	RawEmail   []byte         `json:"-" db:"raw_email"`
	HTMLBody   string         `json:"html_body,omitempty" db:"html_body"`
	TextBody   string         `json:"text_body,omitempty" db:"text_body"`
	Attachments []Attachment   `json:"attachments,omitempty"`
	Flags       []string       `json:"flags,omitempty" db:"flags"`
	ReceivedAt  time.Time      `json:"received_at" db:"received_at"`
}

type Attachment struct {
	ID        string    `json:"id" db:"id"`
	EmailID   string    `json:"email_id" db:"email_id"`
	Filename  string    `json:"filename" db:"filename"`
	MimeType  string    `json:"mime_type" db:"mime_type"`
	Size      int       `json:"size" db:"size"`
	Data      []byte    `json:"-" db:"data"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

type CreateMailboxRequest struct {
	Name string `json:"name"`
}

type Webhook struct {
	ID        string    `json:"id" db:"id"`
	UserID    string    `json:"user_id" db:"user_id"`
	URL       string    `json:"url" db:"url"`
	Secret    string    `json:"-" db:"secret"`
	HasSecret bool      `json:"has_secret" db:"-"`
	Events    string    `json:"events" db:"events"`
	Active    bool      `json:"active" db:"active"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

type WebhookLog struct {
	ID         string    `json:"id" db:"id"`
	WebhookID  string    `json:"webhook_id" db:"webhook_id"`
	EmailID    string    `json:"email_id" db:"email_id"`
	StatusCode int       `json:"status_code" db:"status_code"`
	Response   string    `json:"response" db:"response"`
	Success    bool      `json:"success" db:"success"`
	CreatedAt  time.Time `json:"created_at" db:"created_at"`
}

type CreateWebhookRequest struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
	Events string `json:"events"`
}
