package notif_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"axerp/internal/platform/notif"
)

// The provider contract, exercised against a stub that answers the way Evolution API v2
// does. This is the half of the WhatsApp path that can be proven without credentials: the
// request shape, the apikey header, the instance in the path, how a message id is read out
// of the reply, and that a failure comes back as an error carrying the provider's answer —
// which is what the outbox stores as last_error and retries on.
//
// What it cannot prove is delivery: that needs the real instance and a real number.
type stubEvolution struct {
	t *testing.T

	gotPath  string
	gotKey   string
	gotBody  map[string]any
	requests int
	// respond lets a test choose the status and body for the next call.
	respond func(w http.ResponseWriter)
}

func (s *stubEvolution) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests++
		s.gotPath = r.URL.Path
		s.gotKey = r.Header.Get("apikey")
		s.gotBody = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&s.gotBody)
		if s.gotKey != "test-api-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"unauthorised"}`))
			return
		}
		if s.respond != nil {
			s.respond(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"key":{"id":"3EB0A1B2C3D4E5"}}`))
	})
}

func TestEvolutionSendTextContract(t *testing.T) {
	stub := &stubEvolution{t: t}
	server := httptest.NewServer(stub.handler())
	defer server.Close()

	client := notif.NewEvolution(server.URL, "axerp-noc", "test-api-key")
	id, err := client.SendText(context.Background(), "628123456789", "Halo Budi, tiket selesai.")
	if err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if id != "3EB0A1B2C3D4E5" {
		t.Errorf("message id = %q, want the id from the reply", id)
	}
	if want := "/message/sendText/axerp-noc"; stub.gotPath != want {
		t.Errorf("path = %q, want %q (the instance belongs in the path)", stub.gotPath, want)
	}
	if stub.gotKey != "test-api-key" {
		t.Errorf("apikey header = %q, want it sent on every call", stub.gotKey)
	}
	if got := stub.gotBody["number"]; got != "628123456789" {
		t.Errorf("number = %v", got)
	}
	if got := stub.gotBody["text"]; got != "Halo Budi, tiket selesai." {
		t.Errorf("text = %v", got)
	}
}

func TestEvolutionSendMediaContract(t *testing.T) {
	stub := &stubEvolution{t: t}
	server := httptest.NewServer(stub.handler())
	defer server.Close()

	client := notif.NewEvolution(server.URL, "axerp-noc", "test-api-key")
	_, err := client.SendMedia(context.Background(), "628123456789", notif.Media{
		Type: "image", MimeType: "image/jpeg", Base64: "AAAA", FileName: "selfie.jpg", Caption: "Absen masuk",
	})
	if err != nil {
		t.Fatalf("SendMedia: %v", err)
	}
	if want := "/message/sendMedia/axerp-noc"; stub.gotPath != want {
		t.Errorf("path = %q, want %q", stub.gotPath, want)
	}
	for field, want := range map[string]string{
		"mediatype": "image", "mimetype": "image/jpeg", "media": "AAAA",
		"fileName": "selfie.jpg", "caption": "Absen masuk",
	} {
		if got, _ := stub.gotBody[field].(string); got != want {
			t.Errorf("%s = %q, want %q", field, got, want)
		}
	}
}

// A refused send must be an error that carries the provider's own words: the outbox shows
// that text to the operator and retries on it.
func TestEvolutionReportsProviderFailure(t *testing.T) {
	stub := &stubEvolution{t: t, respond: func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"number not on WhatsApp"}`))
	}}
	server := httptest.NewServer(stub.handler())
	defer server.Close()

	client := notif.NewEvolution(server.URL, "axerp-noc", "test-api-key")
	_, err := client.SendText(context.Background(), "628000000000", "test")
	if err == nil {
		t.Fatal("SendText succeeded against a 400 — the operator would never learn the message was refused")
	}
	for _, want := range []string{"400", "number not on WhatsApp"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err.Error(), want)
		}
	}
}

// A bad or missing apikey must not look like success.
func TestEvolutionRejectsBadApiKey(t *testing.T) {
	stub := &stubEvolution{t: t}
	server := httptest.NewServer(stub.handler())
	defer server.Close()

	client := notif.NewEvolution(server.URL, "axerp-noc", "wrong-key")
	if _, err := client.SendText(context.Background(), "628123456789", "test"); err == nil {
		t.Fatal("SendText succeeded with a wrong apikey")
	}
}

func TestEvolutionConnectionState(t *testing.T) {
	stub := &stubEvolution{t: t, respond: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"instance":{"instanceName":"axerp-noc","state":"open"}}`))
	}}
	server := httptest.NewServer(stub.handler())
	defer server.Close()

	client := notif.NewEvolution(server.URL, "axerp-noc", "test-api-key")
	state, err := client.ConnectionState(context.Background())
	if err != nil {
		t.Fatalf("ConnectionState: %v", err)
	}
	if !strings.Contains(strings.ToLower(state), "open") {
		t.Errorf("state = %q, want something containing 'open'", state)
	}
	if want := "/instance/connectionState/axerp-noc"; stub.gotPath != want {
		t.Errorf("path = %q, want %q", stub.gotPath, want)
	}
}

// Unconfigured must fail loudly rather than silently dropping a customer notification.
func TestEvolutionRefusesWhenUnconfigured(t *testing.T) {
	client := notif.NewEvolution("", "", "")
	if _, err := client.SendText(context.Background(), "628123456789", "test"); err == nil {
		t.Error("SendText succeeded with no base URL or instance")
	}
	client = notif.NewEvolution("http://example.invalid", "axerp-noc", "k")
	if _, err := client.SendText(context.Background(), "   ", "test"); err == nil {
		t.Error("SendText succeeded with an empty recipient")
	}
}
