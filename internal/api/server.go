package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/postcage/internal/logstream"
	"github.com/postcage/internal/mcpserver"
	"github.com/postcage/internal/models"
	"github.com/postcage/internal/store"
	"github.com/postcage/internal/webhook"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"golang.org/x/crypto/bcrypt"
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{3,64}$`)

type authRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newAuthRateLimiter() *authRateLimiter {
	return &authRateLimiter{attempts: make(map[string][]time.Time)}
}

func (rl *authRateLimiter) Middleware(limit int, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := r.RemoteAddr
			if host, _, err := net.SplitHostPort(ip); err == nil {
				ip = host
			}
			now := time.Now()
			cutoff := now.Add(-window)

			rl.mu.Lock()
			recent := rl.attempts[ip][:0]
			for _, t := range rl.attempts[ip] {
				if t.After(cutoff) {
					recent = append(recent, t)
				}
			}
			if len(recent) >= limit {
				rl.attempts[ip] = recent
				rl.mu.Unlock()
				jsonError(w, http.StatusTooManyRequests, "too many attempts, try again later")
				return
			}
			rl.attempts[ip] = append(recent, now)
			rl.mu.Unlock()

			next.ServeHTTP(w, r)
		})
	}
}

type Server struct {
	store       store.Store
	webDir      string
	broadcaster *logstream.Broadcaster
	dispatcher  *webhook.Dispatcher
}

func NewServer(s store.Store, webDir string, broadcaster *logstream.Broadcaster) *Server {
	return &Server{
		store:       s,
		webDir:      webDir,
		broadcaster: broadcaster,
		dispatcher:  webhook.NewDispatcher(s),
	}
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.RealIP)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-API-Key"},
		ExposedHeaders:   []string{"Link"},
		AllowCredentials: false,
		MaxAge:           300,
	}))

	// Serve static files
	if s.webDir != "" {
		fs := http.FileServer(http.Dir(s.webDir))
		r.Get("/*", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			// Serve index.html for root path
			if r.URL.Path == "/" {
				http.ServeFile(w, r, filepath.Join(s.webDir, "index.html"))
				return
			}
			fs.ServeHTTP(w, r)
		})
	}

	// Public routes
	authLimiter := newAuthRateLimiter()
	r.Group(func(r chi.Router) {
		r.Use(authLimiter.Middleware(20, time.Minute))
		r.Post("/api/register", s.register)
		r.Post("/api/login", s.login)
	})
	r.Get("/api/ws", s.handleWebSocket)

	// API routes
	r.Route("/api", func(r chi.Router) {
		r.Use(APIKeyAuth(s.store))

		r.Get("/me", s.getMe)
		r.Put("/ttl", s.updateTTL)
		r.Get("/mailboxes", s.listMailboxes)
		r.Post("/mailboxes", s.createMailbox)
		r.Delete("/mailboxes/{id}", s.deleteMailbox)
		r.Delete("/mailboxes/{id}/emails", s.deleteAllEmails)

		r.Get("/mailboxes/{id}/emails", s.listEmails)
		r.Get("/emails/{id}", s.getEmail)
		r.Put("/emails/{id}/read", s.setEmailReadStatus)
		r.Delete("/emails/{id}", s.deleteEmail)
		r.Post("/emails/batch-delete", s.batchDeleteEmails)
		r.Get("/emails/{id}/raw", s.getRawEmail)
		r.Get("/attachments/{id}", s.getAttachment)
		r.Get("/search", s.searchEmails)
		r.Post("/emails/{id}/forward", s.forwardEmail)
		r.Post("/test-email", s.sendTestEmail)

		r.Get("/webhooks", s.listWebhooks)
		r.Post("/webhooks", s.createWebhook)
		r.Delete("/webhooks/{id}", s.deleteWebhook)
		r.Put("/webhooks/{id}/toggle", s.toggleWebhook)
		r.Post("/webhooks/{id}/test", s.testWebhook)
		r.Get("/webhooks/{id}/logs", s.getWebhookLogs)
	})

	// Health check
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// MCP Streamable HTTP endpoint (authenticated via X-API-Key or Authorization: Bearer)
	mcpHandler := mcpserver.NewHTTPHandler(s.store)
	r.Group(func(r chi.Router) {
		r.Use(APIKeyAuth(s.store))
		r.Handle("/mcp", mcpHandler)
		r.Handle("/mcp/*", mcpHandler)
	})

	return r
}

func APIKeyAuth(s store.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiKey := r.Header.Get("X-API-Key")
			if apiKey == "" {
				if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
					apiKey = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
				}
			}
			if apiKey == "" {
				jsonError(w, http.StatusUnauthorized, "missing X-API-Key header")
				return
			}

			user, err := s.GetUserByAPIKey(r.Context(), apiKey)
			if err != nil {
				log.Printf("Auth error: %v", err)
				jsonError(w, http.StatusInternalServerError, "internal error")
				return
			}
			if user == nil {
				jsonError(w, http.StatusUnauthorized, "invalid API key")
				return
			}

			// Store user ID in context via header (simplified)
			r.Header.Set("X-User-ID", user.ID)
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) listMailboxes(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	mailboxes, err := s.store.GetMailboxesByUser(r.Context(), userID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, mailboxes)
}

func (s *Server) createMailbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Name == "" {
		jsonError(w, http.StatusBadRequest, "name is required")
		return
	}

	userID := r.Header.Get("X-User-ID")
	mailbox, err := s.store.CreateMailbox(r.Context(), userID, req.Name)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}

	jsonResponse(w, http.StatusCreated, mailbox)
}

func (s *Server) verifyMailboxOwnership(w http.ResponseWriter, r *http.Request, mailboxID string) bool {
	userID := r.Header.Get("X-User-ID")
	mb, err := s.store.GetMailbox(r.Context(), mailboxID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if mb == nil {
		jsonError(w, http.StatusNotFound, "mailbox not found")
		return false
	}
	if mb.UserID != userID {
		jsonError(w, http.StatusForbidden, "forbidden")
		return false
	}
	return true
}

func (s *Server) verifyEmailOwnership(w http.ResponseWriter, r *http.Request, emailID string) (*models.Email, bool) {
	userID := r.Header.Get("X-User-ID")
	email, err := s.store.GetEmail(r.Context(), emailID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	if email == nil {
		jsonError(w, http.StatusNotFound, "email not found")
		return nil, false
	}
	mb, err := s.store.GetMailbox(r.Context(), email.MailboxID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	if mb == nil || mb.UserID != userID {
		jsonError(w, http.StatusForbidden, "forbidden")
		return nil, false
	}
	return email, true
}

func (s *Server) deleteMailbox(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !s.verifyMailboxOwnership(w, r, id) {
		return
	}
	if err := s.store.DeleteMailbox(r.Context(), id); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, map[string]string{"deleted": id})
}

func (s *Server) deleteAllEmails(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !s.verifyMailboxOwnership(w, r, id) {
		return
	}
	count, err := s.store.DeleteAllEmailsInMailbox(r.Context(), id)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"deleted": count,
		"mailbox": id,
	})
}

func (s *Server) listEmails(w http.ResponseWriter, r *http.Request) {
	mailboxID := chi.URLParam(r, "id")
	if !s.verifyMailboxOwnership(w, r, mailboxID) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	emails, err := s.store.GetEmailsByMailbox(r.Context(), mailboxID, limit, offset)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, emails)
}

func (s *Server) getEmail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	email, ok := s.verifyEmailOwnership(w, r, id)
	if !ok {
		return
	}
	jsonResponse(w, http.StatusOK, email)
}

func (s *Server) getRawEmail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	email, ok := s.verifyEmailOwnership(w, r, id)
	if !ok {
		return
	}

	w.Header().Set("Content-Type", "message/rfc2822")
	w.Header().Set("Content-Disposition", "attachment; filename=email.eml")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(email.RawEmail)
}

func (s *Server) setEmailReadStatus(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	email, ok := s.verifyEmailOwnership(w, r, id)
	if !ok {
		return
	}

	var req struct {
		Read bool `json:"read"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	var flags []string
	for _, f := range email.Flags {
		if f != `\Seen` {
			flags = append(flags, f)
		}
	}
	if req.Read {
		flags = append(flags, `\Seen`)
	}

	if err := s.store.UpdateEmailFlags(r.Context(), id, flags); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"id":    id,
		"flags": flags,
	})
}

func (s *Server) deleteEmail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, ok := s.verifyEmailOwnership(w, r, id); !ok {
		return
	}
	if err := s.store.DeleteEmail(r.Context(), id); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, map[string]string{"deleted": id})
}

func (s *Server) batchDeleteEmails(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if len(req.IDs) == 0 {
		jsonError(w, http.StatusBadRequest, "ids required")
		return
	}
	if len(req.IDs) > 500 {
		jsonError(w, http.StatusBadRequest, "maximum 500 ids per batch")
		return
	}
	deleted, err := s.store.DeleteEmailsBatch(r.Context(), userID, req.IDs)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, map[string]int64{"deleted": deleted})
}

func (s *Server) getAttachment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	att, err := s.store.GetAttachment(r.Context(), id)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if att == nil {
		jsonError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if _, ok := s.verifyEmailOwnership(w, r, att.EmailID); !ok {
		return
	}

	disp := mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(att.Filename)})
	if disp == "" {
		disp = "attachment"
	}
	w.Header().Set("Content-Type", att.MimeType)
	w.Header().Set("Content-Disposition", disp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(att.Data)
}

func (s *Server) searchEmails(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		jsonError(w, http.StatusBadRequest, "missing query parameter 'q'")
		return
	}

	userID := r.Header.Get("X-User-ID")
	emails, err := s.store.SearchEmails(r.Context(), userID, q)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, emails)
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	apiKey := r.URL.Query().Get("api_key")
	if apiKey == "" {
		apiKey = r.Header.Get("X-API-Key")
	}
	if apiKey == "" {
		jsonError(w, http.StatusUnauthorized, "missing api_key")
		return
	}
	user, err := s.store.GetUserByAPIKey(r.Context(), apiKey)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if user == nil {
		jsonError(w, http.StatusUnauthorized, "invalid API key")
		return
	}
	s.broadcaster.HandleWebSocket(w, r, user.ID)
}

func (s *Server) forwardEmail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	var req struct {
		To []string `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if len(req.To) == 0 {
		jsonError(w, http.StatusBadRequest, "at least one recipient required")
		return
	}

	// Verify ownership of the original email
	orig, ok := s.verifyEmailOwnership(w, r, id)
	if !ok {
		return
	}

	// Get the original user's mailbox to store forwarded copy
	userID := r.Header.Get("X-User-ID")
	mailboxes, err := s.store.GetMailboxesByUser(r.Context(), userID)
	if err != nil || len(mailboxes) == 0 {
		jsonError(w, http.StatusInternalServerError, "no mailbox found")
		return
	}

	// Parse To addresses
	var toAddrs []mail.Address
	for _, to := range req.To {
		addr, err := mail.ParseAddress(to)
		if err == nil {
			toAddrs = append(toAddrs, *addr)
		}
	}

	// Create forwarded email record
	fwdEmail := &models.Email{
		MailboxID:  mailboxes[0].ID,
		FromAddr:   orig.FromAddr,
		ToAddrs:    toAddrs,
		CCAddrs:    orig.CCAddrs,
		Subject:    "Fwd: " + orig.Subject,
		RawEmail:   orig.RawEmail,
		HTMLBody:   orig.HTMLBody,
		TextBody:   orig.TextBody,
	}

	if err := s.store.CreateEmail(r.Context(), fwdEmail); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}

	for _, attMeta := range orig.Attachments {
		att, err := s.store.GetAttachment(r.Context(), attMeta.ID)
		if err != nil || att == nil {
			continue
		}
		_ = s.store.CreateAttachment(r.Context(), &models.Attachment{
			EmailID:  fwdEmail.ID,
			Filename: att.Filename,
			MimeType: att.MimeType,
			Size:     att.Size,
			Data:     att.Data,
		})
	}

	if s.broadcaster != nil {
		s.broadcaster.LogForUser(userID, "email", "Email forwarded", fmt.Sprintf("Subject: %s\nTo: %v", fwdEmail.Subject, req.To))
	}
	s.dispatcher.Dispatch(userID, *fwdEmail)

	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"forwarded": true,
		"id":        fwdEmail.ID,
		"to":        req.To,
	})
}

func (s *Server) sendTestEmail(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	user, err := s.store.GetUserByID(r.Context(), userID)
	if err != nil || user == nil {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req struct {
		MailboxID string `json:"mailbox_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	var mailbox *models.Mailbox
	if req.MailboxID != "" {
		if !s.verifyMailboxOwnership(w, r, req.MailboxID) {
			return
		}
		mailbox, _ = s.store.GetMailbox(r.Context(), req.MailboxID)
	}
	if mailbox == nil {
		mailbox, err = s.store.FindOrCreateMailbox(r.Context(), userID, "inbox")
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	toAddr := fmt.Sprintf("%s@sandbox.local", user.Username)
	if user.Username == "" {
		toAddr = "sandbox@sandbox.local"
	}
	subject := fmt.Sprintf("Test Email (%s)", time.Now().Format("15:04:05"))
	htmlBody := fmt.Sprintf(`<!DOCTYPE html><html><body style="font-family:sans-serif;padding:20px;"><h2>Hello from Postcage!</h2><p>This is a one-click test email sent at <strong>%s</strong>.</p><p><a href="https://example.com">Sample HTTPS Link</a></p></body></html>`, time.Now().Format(time.RFC1123))
	textBody := fmt.Sprintf("Hello from Postcage!\nThis is a one-click test email sent at %s.\nSample link: https://example.com", time.Now().Format(time.RFC1123))
	raw := fmt.Sprintf("From: noreply@sandbox.local\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n%s",
		toAddr, subject, time.Now().Format(time.RFC1123Z), htmlBody)

	email := &models.Email{
		MailboxID: mailbox.ID,
		FromAddr:  "noreply@sandbox.local",
		ToAddrs:   []mail.Address{{Address: toAddr}},
		Subject:   subject,
		RawEmail:  []byte(raw),
		HTMLBody:  htmlBody,
		TextBody:  textBody,
	}
	if err := s.store.CreateEmail(r.Context(), email); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if s.broadcaster != nil {
		details := fmt.Sprintf("From: %s\nTo: [%s]\nSubject: %s", email.FromAddr, toAddr, email.Subject)
		s.broadcaster.LogForUser(userID, "email", fmt.Sprintf("Test email sent to %s", mailbox.Name), details)
	}
	s.dispatcher.Dispatch(userID, *email)

	jsonResponse(w, http.StatusCreated, email)
}

func (s *Server) getMe(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	user, err := s.store.GetUserByID(r.Context(), userID)
	if err != nil || user == nil {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"id":       userID,
		"username": user.Username,
		"api_key":  user.APIKey,
		"ttl":      user.TTL,
	})
}

func (s *Server) updateTTL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TTLHours int `json:"ttl_hours"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.TTLHours < 0 {
		jsonError(w, http.StatusBadRequest, "ttl_hours must be >= 0")
		return
	}

	userID := r.Header.Get("X-User-ID")
	if err := s.store.UpdateTTL(r.Context(), userID, req.TTLHours); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}

	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"ttl_hours": req.TTLHours,
	})
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Username == "" || req.Password == "" {
		jsonError(w, http.StatusBadRequest, "username and password required")
		return
	}
	if !usernamePattern.MatchString(req.Username) {
		jsonError(w, http.StatusBadRequest, "username must be 3-64 alphanumeric, '_' or '-' characters")
		return
	}
	if len(req.Password) < 4 {
		jsonError(w, http.StatusBadRequest, "password must be at least 4 characters")
		return
	}

	// Check if user exists
	existing, _ := s.store.GetUserByUsername(r.Context(), req.Username)
	if existing != nil {
		jsonError(w, http.StatusConflict, "username already taken")
		return
	}

	// Hash password
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}

	// Generate API key
	apiKey := generateAPIKey()

	user, err := s.store.CreateUser(r.Context(), req.Username, string(hash), apiKey)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Create default inbox mailbox for user
	s.store.CreateMailbox(r.Context(), user.ID, "inbox")

	jsonResponse(w, http.StatusCreated, map[string]string{
		"id":       user.ID,
		"username": user.Username,
		"api_key":  user.APIKey,
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	user, err := s.store.GetUserByUsername(r.Context(), req.Username)
	if err != nil || user == nil {
		jsonError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		jsonError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	jsonResponse(w, http.StatusOK, map[string]string{
		"id":       user.ID,
		"username": user.Username,
		"api_key":  user.APIKey,
	})
}

func (s *Server) listWebhooks(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	webhooks, err := s.store.GetWebhooksByUser(r.Context(), userID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if webhooks == nil {
		webhooks = []models.Webhook{}
	}
	jsonResponse(w, http.StatusOK, webhooks)
}

func (s *Server) createWebhook(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	var req models.CreateWebhookRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	if err := webhook.ValidateURL(req.URL); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.Events == "" {
		req.Events = "email.received"
	}

	wh, err := s.store.CreateWebhook(r.Context(), userID, req.URL, req.Secret, req.Events)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusCreated, wh)
}

func (s *Server) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	id := chi.URLParam(r, "id")

	wh, err := s.store.GetWebhookByID(r.Context(), id)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if wh == nil {
		jsonError(w, http.StatusNotFound, "webhook not found")
		return
	}
	if wh.UserID != userID {
		jsonError(w, http.StatusForbidden, "forbidden")
		return
	}

	if err := s.store.DeleteWebhook(r.Context(), id, userID); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) toggleWebhook(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	id := chi.URLParam(r, "id")

	wh, err := s.store.GetWebhookByID(r.Context(), id)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if wh == nil {
		jsonError(w, http.StatusNotFound, "webhook not found")
		return
	}
	if wh.UserID != userID {
		jsonError(w, http.StatusForbidden, "forbidden")
		return
	}

	if err := s.store.ToggleWebhook(r.Context(), id, userID); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	wh.Active = !wh.Active
	jsonResponse(w, http.StatusOK, wh)
}

func (s *Server) testWebhook(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	id := chi.URLParam(r, "id")

	wh, err := s.store.GetWebhookByID(r.Context(), id)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if wh == nil {
		jsonError(w, http.StatusNotFound, "webhook not found")
		return
	}
	if wh.UserID != userID {
		jsonError(w, http.StatusForbidden, "forbidden")
		return
	}

	statusCode, respBody, ok := s.dispatcher.SendTest(*wh)
	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"status_code": statusCode,
		"success":     ok,
		"response":    respBody,
	})
}

func (s *Server) getWebhookLogs(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	id := chi.URLParam(r, "id")

	wh, err := s.store.GetWebhookByID(r.Context(), id)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if wh == nil {
		jsonError(w, http.StatusNotFound, "webhook not found")
		return
	}
	if wh.UserID != userID {
		jsonError(w, http.StatusForbidden, "forbidden")
		return
	}

	logs, err := s.store.GetWebhookLogs(r.Context(), id, 50)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if logs == nil {
		logs = []models.WebhookLog{}
	}
	jsonResponse(w, http.StatusOK, logs)
}

func generateAPIKey() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func jsonResponse(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

func jsonError(w http.ResponseWriter, status int, message string) {
	jsonResponse(w, status, map[string]string{"error": message})
}
