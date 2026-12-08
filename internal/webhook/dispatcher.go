package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/email-sandbox/internal/models"
	"github.com/email-sandbox/internal/store"
)

type Dispatcher struct {
	store  *store.Store
	client *http.Client
}

func NewDispatcher(s *store.Store) *Dispatcher {
	return &Dispatcher{
		store:  s,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (d *Dispatcher) Dispatch(userID string, email models.Email) {
	ctx := context.Background()
	webhooks, err := d.store.GetActiveWebhooksByUser(ctx, userID)
	if err != nil {
		log.Printf("Webhook lookup failed for user %s: %v", userID, err)
		return
	}
	if len(webhooks) == 0 {
		return
	}

	payload := map[string]interface{}{
		"event":       "email.received",
		"email_id":    email.ID,
		"from":        email.FromAddr,
		"to":          email.ToAddrs,
		"cc":          email.CCAddrs,
		"subject":     email.Subject,
		"received_at": email.ReceivedAt,
	}

	for _, wh := range webhooks {
		if wh.Events != "" && wh.Events != "*" && !strings.Contains(wh.Events, "email.received") {
			continue
		}
		go func(w models.Webhook) {
			d.trigger(w, email.ID, payload)
		}(wh)
	}
}

func (d *Dispatcher) trigger(w models.Webhook, emailID string, payload map[string]interface{}) {
	body, err := json.Marshal(payload)
	if err != nil {
		log.Printf("Webhook payload marshal failed: %v", err)
		return
	}

	req, err := http.NewRequest("POST", w.URL, bytes.NewReader(body))
	if err != nil {
		if logErr := d.store.CreateWebhookLog(context.Background(), w.ID, emailID, 0, err.Error(), false); logErr != nil {
			log.Printf("Failed to save webhook log: %v", logErr)
		}
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Event", "email.received")
	req.Header.Set("X-Webhook-ID", w.ID)

	if w.Secret != "" {
		mac := hmac.New(sha256.New, []byte(w.Secret))
		mac.Write(body)
		sig := hex.EncodeToString(mac.Sum(nil))
		req.Header.Set("X-Webhook-Signature", "sha256="+sig)
	}

	resp, err := d.client.Do(req)
	if err != nil {
		if logErr := d.store.CreateWebhookLog(context.Background(), w.ID, emailID, 0, err.Error(), false); logErr != nil {
			log.Printf("Failed to save webhook log: %v", logErr)
		}
		log.Printf("Webhook failed: %v", err)
		return
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	success := resp.StatusCode >= 200 && resp.StatusCode < 300
	if logErr := d.store.CreateWebhookLog(context.Background(), w.ID, emailID, resp.StatusCode, string(respBody), success); logErr != nil {
		log.Printf("Failed to save webhook log: %v", logErr)
	}
}
