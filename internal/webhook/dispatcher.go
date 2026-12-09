package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/email-sandbox/internal/models"
	"github.com/email-sandbox/internal/store"
)

type webhookJob struct {
	webhook models.Webhook
	emailID string
	payload map[string]interface{}
}

type Dispatcher struct {
	store  *store.Store
	client *http.Client
	jobs   chan webhookJob
}

func NewDispatcher(s *store.Store) *Dispatcher {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if os.Getenv("ALLOW_PRIVATE_WEBHOOKS") == "true" {
				return dialer.DialContext(ctx, network, addr)
			}
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if isBlockedIP(ip.IP) {
					return nil, fmt.Errorf("blocked webhook target IP: %s", ip.IP.String())
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}

	d := &Dispatcher{
		store: s,
		client: &http.Client{
			Timeout:   10 * time.Second,
			Transport: transport,
		},
		jobs: make(chan webhookJob, 256),
	}
	for i := 0; i < 4; i++ {
		go d.worker()
	}
	return d
}

func (d *Dispatcher) worker() {
	for job := range d.jobs {
		d.trigger(job.webhook, job.emailID, job.payload)
	}
}

func ValidateURL(rawURL string) error {
	parsed, err := url.ParseRequestURI(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("valid http/https url is required")
	}
	if os.Getenv("ALLOW_PRIVATE_WEBHOOKS") == "true" {
		return nil
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return fmt.Errorf("localhost webhook targets are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil && isBlockedIP(ip) {
		return fmt.Errorf("private or loopback webhook targets are not allowed")
	}
	ips, err := net.LookupIP(host)
	if err == nil {
		for _, ip := range ips {
			if isBlockedIP(ip) {
				return fmt.Errorf("webhook target resolves to a blocked private/loopback IP")
			}
		}
	}
	return nil
}

func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified()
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
		select {
		case d.jobs <- webhookJob{webhook: wh, emailID: email.ID, payload: payload}:
		default:
			log.Printf("Webhook queue full, dropping delivery for webhook %s", wh.ID)
		}
	}
}

func (d *Dispatcher) trigger(w models.Webhook, emailID string, payload map[string]interface{}) {
	body, err := json.Marshal(payload)
	if err != nil {
		log.Printf("Webhook payload marshal failed: %v", err)
		return
	}

	var sig string
	if w.Secret != "" {
		mac := hmac.New(sha256.New, []byte(w.Secret))
		mac.Write(body)
		sig = "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}

	var lastStatus int
	var lastResp string
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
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
		if sig != "" {
			req.Header.Set("X-Webhook-Signature", sig)
		}

		resp, err := d.client.Do(req)
		if err != nil {
			lastStatus = 0
			lastResp = err.Error()
			log.Printf("Webhook attempt %d failed: %v", attempt+1, err)
			continue
		}

		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()

		lastStatus = resp.StatusCode
		lastResp = string(respBody)
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if logErr := d.store.CreateWebhookLog(context.Background(), w.ID, emailID, lastStatus, lastResp, true); logErr != nil {
				log.Printf("Failed to save webhook log: %v", logErr)
			}
			return
		}
		if resp.StatusCode < 500 {
			break
		}
	}

	if logErr := d.store.CreateWebhookLog(context.Background(), w.ID, emailID, lastStatus, lastResp, false); logErr != nil {
		log.Printf("Failed to save webhook log: %v", logErr)
	}
}

func (d *Dispatcher) SendTest(w models.Webhook) (int, string, bool) {
	payload := map[string]interface{}{
		"event":      "webhook.test",
		"webhook_id": w.ID,
		"message":    "Test webhook from Email Sandbox",
		"sent_at":    time.Now().UTC(),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err.Error(), false
	}

	req, err := http.NewRequest("POST", w.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err.Error(), false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Event", "webhook.test")
	req.Header.Set("X-Webhook-ID", w.ID)
	if w.Secret != "" {
		mac := hmac.New(sha256.New, []byte(w.Secret))
		mac.Write(body)
		req.Header.Set("X-Webhook-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return 0, err.Error(), false
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return resp.StatusCode, string(respBody), resp.StatusCode >= 200 && resp.StatusCode < 300
}
