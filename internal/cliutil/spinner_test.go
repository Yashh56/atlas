package cliutil

import "testing"

func TestSpinner_NilReceiverSafe(t *testing.T) {
	var s *Spinner
	s.UpdateMessage("ignored")
	s.Stop()
}

func TestSpinner_NonInteractivePlainMode(t *testing.T) {
	orig := NonInteractive
	NonInteractive = true
	t.Cleanup(func() {
		NonInteractive = orig
	})

	s := StartSpinner("Step 1")
	if s == nil {
		t.Fatal("expected non-nil spinner")
	}
	if !s.plain {
		t.Fatal("expected plain mode when NonInteractive is true")
	}
	if s.lastMsg != "Step 1" {
		t.Fatalf("lastMsg = %q, want %q", s.lastMsg, "Step 1")
	}

	// Duplicate message should be a no-op
	s.UpdateMessage("Step 1")
	if s.lastMsg != "Step 1" {
		t.Fatalf("lastMsg = %q, want %q", s.lastMsg, "Step 1")
	}

	// Distinct message updates lastMsg
	s.UpdateMessage("Step 2")
	if s.lastMsg != "Step 2" {
		t.Fatalf("lastMsg = %q, want %q", s.lastMsg, "Step 2")
	}

	// Stop is idempotent
	s.Stop()
	s.Stop()
}
