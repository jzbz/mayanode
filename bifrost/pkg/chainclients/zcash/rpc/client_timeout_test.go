package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

func TestNewZcashClientForwardsTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body json.RawMessage
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-request.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	client, err := NewZcashClient(server.URL, "user", "password", 0, zerolog.Nop(), 100*time.Millisecond)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	t.Cleanup(client.Shutdown)
	t.Cleanup(func() { close(release) })
	done := make(chan error, 1)
	go func() { _, heightErr := client.GetLatestHeight(); done <- heightErr }()
	select {
	case err = <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected forwarded deadline, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Zcash constructor did not forward timeout")
	}
}
