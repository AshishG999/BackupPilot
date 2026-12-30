// Package notify sends run results to a webhook (generic JSON, Slack or Discord).
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

type Settings struct {
	WebhookURL string `json:"webhook_url"`
	Kind       string `json:"kind"` // generic | slack | discord
	OnSuccess  bool   `json:"on_success"`
	OnFailure  bool   `json:"on_failure"`
}

type Event struct {
	Kind      string `json:"kind"` // backup | restore | test
	Plan      string `json:"plan"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	Duration  string `json:"duration"`
	RunID     int64  `json:"run_id"`
}

type Notifier struct {
	Load   func(ctx context.Context) (*Settings, error)
	client *http.Client
}

func New(load func(ctx context.Context) (*Settings, error)) *Notifier {
	return &Notifier{Load: load, client: &http.Client{Timeout: 15 * time.Second}}
}

func (n *Notifier) RunFinished(ctx context.Context, e Event) {
	s, err := n.Load(ctx)
	if err != nil || s == nil || s.WebhookURL == "" {
		return
	}
	ok := e.Status == "success"
	if (ok && !s.OnSuccess) || (!ok && !s.OnFailure) {
		return
	}
	if err := n.Send(ctx, s, e); err != nil {
		slog.Warn("notification failed", "err", err)
	}
}

func (n *Notifier) Send(ctx context.Context, s *Settings, e Event) error {
	icon := "✅"
	if e.Status != "success" {
		icon = "❌"
	}
	text := fmt.Sprintf("%s BackupPilot %s %s — plan %q (run #%d, %s)", icon, e.Kind, e.Status, e.Plan, e.RunID, e.Duration)
	if e.Error != "" {
		text += "\n" + e.Error
	}
	var body any = e
	switch s.Kind {
	case "slack":
		body = map[string]string{"text": text}
	case "discord":
		body = map[string]string{"content": text}
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.WebhookURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "BackupPilot")
	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
