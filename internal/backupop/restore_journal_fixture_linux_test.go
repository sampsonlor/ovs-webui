//go:build linux

package backupop

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
)

const maxJournalBytes = 1024

var errJournal = errors.New("invalid paired restore journal")

// Journal binds one offline install attempt to the independently reviewed
// stage, scope, decision, and closed before/prepared images for each owner.
type Journal struct {
	Version      int      `json:"version"`
	ID           string   `json:"id"`
	ReviewSHA256 string   `json:"review_sha256"`
	Decision     Decision `json:"decision"`
	Images       Images   `json:"images"`
}

func (j Journal) encode() ([]byte, error) {
	if j.Version != 1 || !validLowerHex(j.ID, 16) || !validLowerHex(j.ReviewSHA256, 32) {
		return nil, errJournal
	}
	if _, err := Next(j.Decision, j.Images, j.Images.Before); err != nil {
		return nil, errJournal
	}
	content, err := json.Marshal(j)
	if err != nil || len(content) >= maxJournalBytes {
		return nil, errJournal
	}
	return append(content, '\n'), nil
}

func decodeJournal(content []byte, expectedReview string) (Journal, error) {
	var j Journal
	if len(content) > maxJournalBytes || json.Unmarshal(content, &j) != nil ||
		j.ReviewSHA256 != expectedReview {
		return Journal{}, errJournal
	}
	canonical, err := j.encode()
	if err != nil || !bytes.Equal(canonical, content) {
		return Journal{}, errJournal
	}
	return j, nil
}

func validLowerHex(text string, bytesCount int) bool {
	if len(text) != bytesCount*2 {
		return false
	}
	raw, err := hex.DecodeString(text)
	return err == nil && hex.EncodeToString(raw) == text
}
