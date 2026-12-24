// Package notif talks to a WhatsApp gateway. The only implementation today is
// Evolution API v2 (the client's existing vendor), behind an interface so a
// vendor gateway or the official Cloud API can replace it without touching the
// modules that raise notifications.
package notif

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var (
	ErrNotConfigured = errors.New("notif: gateway belum dikonfigurasi")
	ErrNoRecipient   = errors.New("notif: penerima tidak tersedia")
)

// Media is an image/document attachment.
type Media struct {
	Type     string `json:"mediatype"` // image | document
	MimeType string `json:"mimetype"`
	Base64   string `json:"media"`
	FileName string `json:"fileName,omitempty"`
	Caption  string `json:"caption,omitempty"`
}

type Provider interface {
	Name() string
	SendText(ctx context.Context, to, body string) (messageID string, err error)
	SendMedia(ctx context.Context, to string, media Media) (messageID string, err error)
	ConnectionState(ctx context.Context) (state string, err error)
}

// Evolution is an Evolution API v2 client (instance-scoped endpoints, apikey
// header). Endpoint shapes follow v2: /message/sendText/{instance},
// /message/sendMedia/{instance}, /instance/connectionState/{instance}.
type Evolution struct {
	BaseURL  string
	Instance string
	APIKey   string
	Client   *http.Client
}

func NewEvolution(baseURL, instance, apiKey string) *Evolution {
	return &Evolution{
		BaseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Instance: strings.TrimSpace(instance),
		APIKey:   strings.TrimSpace(apiKey),
		Client:   &http.Client{Timeout: 20 * time.Second},
	}
}

func (e *Evolution) Name() string { return "evolution" }

func (e *Evolution) configured() error {
	if e.BaseURL == "" || e.Instance == "" {
		return ErrNotConfigured
	}
	return nil
}

func (e *Evolution) SendText(ctx context.Context, to, body string) (string, error) {
	if err := e.configured(); err != nil {
		return "", err
	}
	if strings.TrimSpace(to) == "" {
		return "", ErrNoRecipient
	}
	return e.post(ctx, "/message/sendText/"+e.Instance, map[string]any{
		"number": to,
		"text":   body,
	})
}

func (e *Evolution) SendMedia(ctx context.Context, to string, media Media) (string, error) {
	if err := e.configured(); err != nil {
		return "", err
	}
	if strings.TrimSpace(to) == "" {
		return "", ErrNoRecipient
	}
	if media.Type == "" {
		media.Type = "image"
	}
	return e.post(ctx, "/message/sendMedia/"+e.Instance, map[string]any{
		"number":    to,
		"mediatype": media.Type,
		"mimetype":  media.MimeType,
		"caption":   media.Caption,
		"media":     media.Base64,
		"fileName":  media.FileName,
	})
}

func (e *Evolution) ConnectionState(ctx context.Context) (string, error) {
	if err := e.configured(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		e.BaseURL+"/instance/connectionState/"+e.Instance, nil)
	if err != nil {
		return "", err
	}
	e.addHeaders(req)

	resp, err := e.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("notif: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("notif: state %d: %s", resp.StatusCode, summarise(raw))
	}

	var payload struct {
		Instance struct {
			State string `json:"state"`
		} `json:"instance"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("notif: balasan tidak dikenali: %s", summarise(raw))
	}
	return payload.Instance.State, nil
}

func (e *Evolution) post(ctx context.Context, path string, body any) (string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	e.addHeaders(req)

	resp, err := e.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("notif: %w", err)
	}
	defer resp.Body.Close()

	responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("notif: kirim gagal (%d): %s", resp.StatusCode, summarise(responseBody))
	}

	// v2 answers with {"key": {"id": "..."}} (some builds wrap it in an array).
	var single struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
	}
	if err := json.Unmarshal(responseBody, &single); err == nil && single.Key.ID != "" {
		return single.Key.ID, nil
	}
	var list []struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
	}
	if err := json.Unmarshal(responseBody, &list); err == nil && len(list) > 0 {
		return list[0].Key.ID, nil
	}
	return "", nil // accepted but no id returned: not an error
}

func (e *Evolution) addHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	if e.APIKey != "" {
		req.Header.Set("apikey", e.APIKey)
	}
}

// Render replaces {{placeholders}} in a template body.
//
// Any placeholder the producer did not fill is removed rather than left in the
// message: a customer-facing notification must never read "Halo {{employee}}".
func Render(body string, vars map[string]string) string {
	out := body
	for key, value := range vars {
		out = strings.ReplaceAll(out, "{{"+key+"}}", value)
	}
	out = leftoverPlaceholder.ReplaceAllString(out, "")

	// Collapse the blank lines an empty placeholder can leave behind.
	out = blankLines.ReplaceAllString(out, "\n\n")
	return strings.TrimSpace(out)
}

var (
	// Also matches a degenerate {{}} so no placeholder syntax can survive.
	leftoverPlaceholder = regexp.MustCompile(`\{\{\s*[A-Za-z0-9_.]*\s*\}\}`)
	blankLines          = regexp.MustCompile(`\n{3,}`)
)

func summarise(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	text = strings.ReplaceAll(text, "\n", " ")
	if len(text) > 220 {
		return text[:220] + "…"
	}
	return text
}
