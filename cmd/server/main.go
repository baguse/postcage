package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/email-sandbox/internal/api"
	imaplib "github.com/email-sandbox/internal/imap"
	"github.com/email-sandbox/internal/logstream"
	smtplib "github.com/email-sandbox/internal/smtp"
	"github.com/email-sandbox/internal/store"
	"github.com/email-sandbox/internal/webhook"
	"github.com/emersion/go-smtp"
	_ "github.com/lib/pq"
)

func main() {
	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		connStr = "postgres://admin:secret@localhost:6547/email-ssandbox?sslmode=disable"
	}

	httpAddr := os.Getenv("HTTP_ADDR")
	if httpAddr == "" {
		httpAddr = ":8080"
	}

	smtpAddr := os.Getenv("SMTP_ADDR")
	if smtpAddr == "" {
		smtpAddr = "0.0.0.0:1025"
	}

	imapAddr := os.Getenv("IMAP_ADDR")
	if imapAddr == "" {
		imapAddr = "0.0.0.0:1143"
	}

	ctx := context.Background()

	// Create store and run migrations
	s, err := store.New(ctx, connStr)
	if err != nil {
		log.Fatalf("Failed to create store: %v", err)
	}
	defer s.Close()

	if err := s.Migrate(ctx); err != nil {
		log.Fatalf("Failed to run migrations: %v", err)
	}

	// Background cleanup goroutine
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			count, err := s.PurgeExpiredEmails(context.Background())
			if err != nil {
				log.Printf("TTL cleanup error: %v", err)
			} else if count > 0 {
				log.Printf("TTL cleanup: deleted %d expired email(s)", count)
			}
		}
	}()

	// Shared broadcaster & webhook dispatcher
	broadcaster := logstream.NewBroadcaster()
	dispatcher := webhook.NewDispatcher(s)

	// Start SMTP server
	go func() {
		backend := smtplib.NewBackend(s, broadcaster, dispatcher)
		smtpServer := smtp.NewServer(backend)
		smtpServer.Addr = smtpAddr
		smtpServer.Domain = "localhost"
		smtpServer.ReadTimeout = 30 * time.Second
		smtpServer.WriteTimeout = 30 * time.Second
		smtpServer.MaxMessageBytes = 1024 * 1024
		smtpServer.MaxRecipients = 50
		smtpServer.AllowInsecureAuth = true

		ln, err := net.Listen("tcp", smtpAddr)
		if err != nil {
			log.Fatalf("Failed to listen on %s: %v", smtpAddr, err)
		}
		log.Printf("SMTP server listening on %s", ln.Addr().String())
		if err := smtpServer.Serve(ln); err != nil {
			log.Fatalf("SMTP server error: %v", err)
		}
	}()

	// Start IMAP server
	go func() {
		imapServer := imaplib.NewServer(s)
		ln, err := net.Listen("tcp", imapAddr)
		if err != nil {
			log.Fatalf("Failed to listen on %s: %v", imapAddr, err)
		}
		log.Printf("IMAP server listening on %s", ln.Addr().String())
		if err := imapServer.Serve(ln); err != nil {
			log.Fatalf("IMAP server error: %v", err)
		}
	}()

	// Start HTTP server
	webDir := os.Getenv("WEB_DIR")
	if webDir == "" {
		webDir = "web"
	}
	server := api.NewServer(s, webDir, broadcaster)

	log.Printf("HTTP server listening on %s", httpAddr)
	if err := http.ListenAndServe(httpAddr, server.Router()); err != nil {
		log.Fatalf("HTTP server error: %v", err)
	}
}
