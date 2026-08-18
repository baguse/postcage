package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"
	"os"
	"time"

	smtplib "github.com/email-sandbox/internal/smtp"
	"github.com/email-sandbox/internal/store"
	"github.com/emersion/go-smtp"
	_ "github.com/lib/pq"
)

func main() {
	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		connStr = "postgres://admin:secret@localhost:6547/email-ssandbox?sslmode=disable"
	}

	ctx := context.Background()

	// Create store and run migrations
	db, err := sql.Open("postgres", connStr)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer db.Close()

	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("Failed to ping database: %v", err)
	}

	s, err := store.New(ctx, connStr)
	if err != nil {
		log.Fatalf("Failed to create store: %v", err)
	}
	defer s.Close()

	if err := s.Migrate(ctx); err != nil {
		log.Fatalf("Failed to run migrations: %v", err)
	}

	// Create SMTP backend and server
	backend := smtplib.NewBackend(s)
	smtpServer := smtp.NewServer(backend)

	smtpServer.Addr = "0.0.0.0:1025"
	smtpServer.Domain = "localhost"
	smtpServer.ReadTimeout = 30 * time.Second
	smtpServer.WriteTimeout = 30 * time.Second
	smtpServer.MaxMessageBytes = 1024 * 1024 // 1MB
	smtpServer.MaxRecipients = 50
	smtpServer.AllowInsecureAuth = true

	ln, err := net.Listen("tcp", smtpServer.Addr)
	if err != nil {
		log.Fatalf("Failed to listen on %s: %v", smtpServer.Addr, err)
	}
	log.Println("SMTP server listening on", ln.Addr().String())
	if err := smtpServer.Serve(ln); err != nil {
		log.Fatalf("SMTP server error: %v", err)
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
