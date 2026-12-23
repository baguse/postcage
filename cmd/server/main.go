package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/postcage/internal/api"
	imaplib "github.com/postcage/internal/imap"
	"github.com/postcage/internal/logstream"
	"github.com/postcage/internal/mcpserver"
	"github.com/postcage/internal/models"
	smtplib "github.com/postcage/internal/smtp"
	"github.com/postcage/internal/store"
	"github.com/postcage/internal/webhook"
	"github.com/emersion/go-smtp"
	_ "github.com/lib/pq"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		connStr = "sqlite://data/postcage.db"
		log.Printf("DATABASE_URL not set; using embedded SQLite (%s)", connStr)
	} else {
		log.Println("Using configured DATABASE_URL")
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Create store and run migrations
	s, err := store.New(ctx, connStr)
	if err != nil {
		log.Fatalf("Failed to create store: %v", err)
	}
	defer s.Close()

	if err := s.Migrate(ctx); err != nil {
		log.Fatalf("Failed to run migrations: %v", err)
	}

	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		runMCPStdio(ctx, s)
		return
	}

	// Background cleanup goroutine
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				count, err := s.PurgeExpiredEmails(context.Background())
				if err != nil {
					log.Printf("TTL cleanup error: %v", err)
				} else if count > 0 {
					log.Printf("TTL cleanup: deleted %d expired email(s)", count)
				}
			}
		}
	}()

	// Shared broadcaster & webhook dispatcher
	broadcaster := logstream.NewBroadcaster()
	dispatcher := webhook.NewDispatcher(s)

	// Optional TLS configuration for STARTTLS (SMTP/IMAP) and HTTPS
	var tlsConfig *tls.Config
	certFile := os.Getenv("TLS_CERT_FILE")
	keyFile := os.Getenv("TLS_KEY_FILE")
	if certFile != "" && keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			log.Fatalf("Failed to load TLS certificate: %v", err)
		}
		tlsConfig = &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		}
		log.Println("TLS enabled for SMTP/IMAP STARTTLS")
	}

	// Start SMTP server
	backend := smtplib.NewBackend(s, broadcaster, dispatcher)
	smtpServer := smtp.NewServer(backend)
	smtpServer.Addr = smtpAddr
	smtpServer.Domain = "localhost"
	smtpServer.TLSConfig = tlsConfig
	smtpServer.ReadTimeout = 30 * time.Second
	smtpServer.WriteTimeout = 30 * time.Second
	smtpServer.MaxMessageBytes = 1024 * 1024
	smtpServer.MaxRecipients = 50
	smtpServer.AllowInsecureAuth = true

	smtpLn, err := net.Listen("tcp", smtpAddr)
	if err != nil {
		log.Fatalf("Failed to listen on %s: %v", smtpAddr, err)
	}
	go func() {
		log.Printf("SMTP server listening on %s", smtpLn.Addr().String())
		if err := smtpServer.Serve(smtpLn); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Printf("SMTP server error: %v", err)
		}
	}()

	// Start IMAP server
	imapServer := imaplib.NewServer(s, tlsConfig)
	imapLn, err := net.Listen("tcp", imapAddr)
	if err != nil {
		log.Fatalf("Failed to listen on %s: %v", imapAddr, err)
	}
	go func() {
		log.Printf("IMAP server listening on %s", imapLn.Addr().String())
		if err := imapServer.Serve(imapLn); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Printf("IMAP server error: %v", err)
		}
	}()

	// Start HTTP server with timeouts
	webDir := os.Getenv("WEB_DIR")
	if webDir == "" {
		webDir = "web"
	}
	server := api.NewServer(s, webDir, broadcaster)
	httpServer := &http.Server{
		Addr:              httpAddr,
		Handler:           server.Router(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		if os.Getenv("HTTP_TLS") == "true" && certFile != "" && keyFile != "" {
			log.Printf("HTTPS server listening on %s", httpAddr)
			if err := httpServer.ListenAndServeTLS(certFile, keyFile); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Fatalf("HTTPS server error: %v", err)
			}
			return
		}
		log.Printf("HTTP server listening on %s", httpAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("Shutting down servers...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP shutdown error: %v", err)
	}
	if err := smtpServer.Close(); err != nil {
		log.Printf("SMTP shutdown error: %v", err)
	}
	if err := imapServer.Close(); err != nil {
		log.Printf("IMAP shutdown error: %v", err)
	}
}

func runMCPStdio(ctx context.Context, s store.Store) {
	var user *models.User
	var err error
	if apiKey := os.Getenv("POSTCAGE_API_KEY"); apiKey != "" {
		user, err = s.GetUserByAPIKey(ctx, apiKey)
	} else if username := os.Getenv("POSTCAGE_USER"); username != "" {
		user, err = s.GetUserByUsername(ctx, username)
	} else {
		log.Fatal("Set POSTCAGE_API_KEY or POSTCAGE_USER when running 'postcage mcp'")
	}
	if err != nil {
		log.Fatalf("Failed to load MCP user: %v", err)
	}
	if user == nil {
		log.Fatal("MCP user not found")
	}
	if err := mcpserver.NewServer(s, user.ID).Run(ctx, &mcp.StdioTransport{}); err != nil {
		log.Fatalf("MCP server error: %v", err)
	}
}
