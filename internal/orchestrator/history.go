package orchestrator

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/state"
)

const (
	historyFile       = "history.json"
	maxHistoryEntries = 50
)

// HistoryEntry records a single deployment outcome in .atlas/history.json.
type HistoryEntry struct {
	ID          string    `json:"id"`
	SessionID   string    `json:"session_id,omitempty"`
	Provider    string    `json:"provider"`
	Environment string    `json:"environment"`
	CommitSHA   string    `json:"commit_sha,omitempty"`
	URL         string    `json:"url"`
	ProviderRef string    `json:"provider_ref,omitempty"`
	SiteID      string    `json:"site_id,omitempty"`
	ServiceID   string    `json:"service_id,omitempty"`
	ProjectID   string    `json:"project_id,omitempty"`
	Healthy     bool      `json:"healthy"`
	DeployedAt  time.Time `json:"deployed_at"`
}

func newHistoryID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "dep_" + hex.EncodeToString(b[:])
}

// AppendHistory prepends entry to atlasDir/history.json, capping at maxHistoryEntries.
func AppendHistory(atlasDir string, entry HistoryEntry) error {
	return withDeploymentFileLock(atlasDir, historyFile, func() error {
		if strings.TrimSpace(entry.ID) == "" {
			entry.ID = newHistoryID()
		}
		if entry.DeployedAt.IsZero() {
			entry.DeployedAt = time.Now().UTC()
		}

		var entries []HistoryEntry
		if err := state.LoadJSON(atlasDir, historyFile, &entries); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}

		entries = append([]HistoryEntry{entry}, entries...)
		if len(entries) > maxHistoryEntries {
			entries = entries[:maxHistoryEntries]
		}
		return state.SaveJSON(atlasDir, historyFile, entries)
	})
}

// LoadHistory reads atlasDir/history.json.
// If the file does not exist, it returns (nil, nil).
func LoadHistory(atlasDir string) ([]HistoryEntry, error) {
	var entries []HistoryEntry
	if err := state.LoadJSON(atlasDir, historyFile, &entries); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return entries, nil
}

// FindHistoryEntry locates a deployment in entries by exact ID, exact ProviderRef,
// or unique case-insensitive CommitSHA prefix.
func FindHistoryEntry(entries []HistoryEntry, target string) (*HistoryEntry, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("rollback target cannot be empty")
	}

	// 1. Exact ID match.
	for i := range entries {
		if entries[i].ID == target {
			e := entries[i]
			return &e, nil
		}
	}

	// 2. Exact ProviderRef match.
	var refMatches []int
	for i := range entries {
		if entries[i].ProviderRef != "" && entries[i].ProviderRef == target {
			refMatches = append(refMatches, i)
		}
	}
	if len(refMatches) == 1 {
		e := entries[refMatches[0]]
		return &e, nil
	}
	if len(refMatches) > 1 {
		return nil, fmt.Errorf("ambiguous provider ref %q matched %d deployments in history", target, len(refMatches))
	}

	// 3. Unique CommitSHA prefix match (case-insensitive).
	lowerTarget := strings.ToLower(target)
	var shaMatches []int
	for i := range entries {
		if entries[i].CommitSHA != "" && strings.HasPrefix(strings.ToLower(entries[i].CommitSHA), lowerTarget) {
			shaMatches = append(shaMatches, i)
		}
	}
	if len(shaMatches) == 1 {
		e := entries[shaMatches[0]]
		return &e, nil
	}
	if len(shaMatches) > 1 {
		return nil, fmt.Errorf("ambiguous commit SHA prefix %q matched %d deployments in history", target, len(shaMatches))
	}

	return nil, fmt.Errorf("no deployment matching %q found in history", target)
}
