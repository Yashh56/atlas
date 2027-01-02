package orchestrator

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadHistory_MissingReturnsNil(t *testing.T) {
	atlasDir := filepath.Join(t.TempDir(), ".atlas")
	got, err := LoadHistory(atlasDir)
	if err != nil {
		t.Fatalf("expected nil error on missing file, got %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil slice on missing file, got %+v", got)
	}
}

func TestAppendHistory_PrependsCapsAndAssignsID(t *testing.T) {
	atlasDir := filepath.Join(t.TempDir(), ".atlas")
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	for i := 0; i < maxHistoryEntries+5; i++ {
		err := AppendHistory(atlasDir, HistoryEntry{
			Provider:    "vercel",
			Environment: "production",
			CommitSHA:   fmt.Sprintf("abc%04d", i),
			URL:         fmt.Sprintf("https://app-%d.vercel.app", i),
			ProviderRef: fmt.Sprintf("dpl_%d", i),
			Healthy:     i%2 == 0,
			DeployedAt:  base.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatalf("AppendHistory(%d) failed: %v", i, err)
		}
	}

	got, err := LoadHistory(atlasDir)
	if err != nil {
		t.Fatalf("LoadHistory failed: %v", err)
	}
	if len(got) != maxHistoryEntries {
		t.Fatalf("expected %d entries, got %d", maxHistoryEntries, len(got))
	}
	if got[0].ProviderRef != fmt.Sprintf("dpl_%d", maxHistoryEntries+4) {
		t.Fatalf("expected newest entry first, got %q", got[0].ProviderRef)
	}
	if !strings.HasPrefix(got[0].ID, "dep_") || len(got[0].ID) != 12 {
		t.Fatalf("expected auto-assigned dep_XXXXXXXX ID, got %q", got[0].ID)
	}
	if got[len(got)-1].ProviderRef != "dpl_5" {
		t.Fatalf("expected oldest retained entry dpl_5, got %q", got[len(got)-1].ProviderRef)
	}
}

func TestFindHistoryEntry(t *testing.T) {
	entries := []HistoryEntry{
		{ID: "dep_11111111", Provider: "vercel", ProviderRef: "dpl_same", CommitSHA: "abcdef123456"},
		{ID: "dep_22222222", Provider: "vercel", ProviderRef: "dpl_same", CommitSHA: "abcfff999999"},
		{ID: "dep_33333333", Provider: "netlify", ProviderRef: "nf_unique", CommitSHA: "deadbeef0001"},
	}

	// Empty target.
	if _, err := FindHistoryEntry(entries, "   "); err == nil {
		t.Fatal("expected error for empty target")
	}

	// Exact ID match.
	e, err := FindHistoryEntry(entries, "dep_22222222")
	if err != nil || e.ID != "dep_22222222" {
		t.Fatalf("expected exact ID match dep_22222222, got %+v err=%v", e, err)
	}

	// Exact ProviderRef match.
	e, err = FindHistoryEntry(entries, "nf_unique")
	if err != nil || e.ID != "dep_33333333" {
		t.Fatalf("expected exact ProviderRef match dep_33333333, got %+v err=%v", e, err)
	}

	// Ambiguous ProviderRef match.
	if _, err := FindHistoryEntry(entries, "dpl_same"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous provider ref error, got %v", err)
	}

	// Unique CommitSHA prefix match (case-insensitive).
	e, err = FindHistoryEntry(entries, "DEADBEEF")
	if err != nil || e.ID != "dep_33333333" {
		t.Fatalf("expected commit SHA prefix match dep_33333333, got %+v err=%v", e, err)
	}

	// Ambiguous CommitSHA prefix match.
	if _, err := FindHistoryEntry(entries, "abc"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous commit SHA error, got %v", err)
	}

	// Not found.
	if _, err := FindHistoryEntry(entries, "missing_ref"); err == nil || !strings.Contains(err.Error(), "no deployment matching") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}
