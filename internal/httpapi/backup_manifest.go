package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"

	"github.com/boond-dev/server/internal/domain"
)

const backupSchema = "boond.backup.v1"

type backupCounts struct {
	Collections int `json:"collections"`
	Raindrops   int `json:"raindrops"`
	Tags        int `json:"tags"`
	Highlights  int `json:"highlights"`
}

type backupManifest struct {
	Schema       string               `json:"schema"`
	Version      int                  `json:"version"`
	CreatedAt    string               `json:"createdAt"`
	User         *domain.User         `json:"user"`
	Config       map[string]any       `json:"config"`
	Collections  []*domain.Collection `json:"collections"`
	Raindrops    []map[string]any     `json:"raindrops"`
	Tags         []string             `json:"tags"`
	Counts       backupCounts         `json:"counts"`
	Checksum     string               `json:"checksum,omitempty"`
	ChecksumAlgo string               `json:"checksumAlgorithm,omitempty"`
}

func buildBackupManifest(user *domain.User, items []*domain.Raindrop, collections []*domain.Collection) ([]byte, error) {
	manifest := &backupManifest{
		Schema:       backupSchema,
		Version:      1,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		User:         user,
		Config:       user.Config,
		Collections:  collections,
		Raindrops:    make([]map[string]any, 0, len(items)),
		ChecksumAlgo: "sha256",
	}

	tagSet := map[string]bool{}
	for _, item := range items {
		for _, tag := range item.Tags {
			tagSet[tag] = true
		}
		manifest.Counts.Highlights += len(item.Highlights)

		raw, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		// Preserve internal fields that the public Raindrop DTO deliberately hides.
		if item.Canonical != "" {
			m["canonical"] = item.Canonical
		}
		if item.DuplicateKey != "" {
			m["duplicateKey"] = item.DuplicateKey
		}
		if item.TrashedFrom != 0 {
			m["trashedFrom"] = item.TrashedFrom
		}
		manifest.Raindrops = append(manifest.Raindrops, m)
	}

	manifest.Tags = make([]string, 0, len(tagSet))
	for tag := range tagSet {
		manifest.Tags = append(manifest.Tags, tag)
	}
	sort.Strings(manifest.Tags)
	manifest.Counts.Collections = len(collections)
	manifest.Counts.Raindrops = len(items)
	manifest.Counts.Tags = len(manifest.Tags)

	// The digest covers the document with the checksum field emptied. Both sides
	// hash the generic JSON form so the importer can recompute it from a parsed
	// object.
	manifest.Checksum = ""
	raw, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, err
	}
	generic["checksum"] = ""
	canonical, err := json.Marshal(generic)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canonical)
	manifest.Checksum = "sha256:" + hex.EncodeToString(sum[:])
	return json.MarshalIndent(manifest, "", "  ")
}
