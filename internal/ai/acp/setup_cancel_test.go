package acp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
)

func TestInitializeLocalCancellation(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	if err := peer.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	s := &Session{}
	s.conn = sdk.NewClientSideConnection(s, client, client)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.initialize(ctx) }()
	var req struct{ Method string }
	if err := json.NewDecoder(peer).Decode(&req); err != nil || req.Method != "initialize" {
		t.Fatalf("initialize request: %q, %v", req.Method, err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("local cancellation was lost at the SDK boundary: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled initialize did not finish")
	}
}

func TestSetupCancellationPreservesOtherFailures(t *testing.T) {
	rpc := sdk.NewRequestCancelled(nil)
	if setupRequestError(t.Context(), rpc) != rpc {
		t.Fatal("an agent's own refusal was treated as a local cancellation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, err := range []error{sdk.NewInternalError(nil), errors.Join(rpc, errors.New("cleanup failed"))} {
		if setupRequestError(ctx, err) != err {
			t.Fatal("local cancellation masked an independent failure")
		}
	}
	s := &Session{closing: true}
	if _, err := s.beginTurn(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Close overtook a cancelled prompt: %v", err)
	}
	if _, err := s.beginTurn(t.Context()); !errors.Is(err, errSession) {
		t.Fatalf("a closed session with a live caller returned %v", err)
	}
}
