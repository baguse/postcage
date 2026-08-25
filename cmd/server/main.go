package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/email-sandbox/internal/api"
	"github.com/email-sandbox/internal/store"
)

func main() {
	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		connStr = "postgres://admin:secret@localhost:6547/email-ssandbox?sslmode=disable"
	}

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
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

	// Create API server
	webDir := os.Getenv("WEB_DIR")
	if webDir == "" {
		webDir = "web"
	}
	server := api.NewServer(s, webDir)

	log.Printf("Starting HTTP server on %s", addr)
	if err := http.ListenAndServe(addr, server.Router()); err != nil {
		log.Fatalf("HTTP server error: %v", err)
	}
}
