//go:build linux

package backupop

import (
	"bytes"
	"strings"
	"testing"
)

func journalFixture() Journal {
	return Journal{
		Version: 1, ID: strings.Repeat("1", 32), ReviewSHA256: strings.Repeat("2", 64),
		Decision: Install,
		Images: Images{
			Before:   Pair{Manager: strings.Repeat("a", 64), Web: strings.Repeat("b", 64)},
			Prepared: Pair{Manager: strings.Repeat("c", 64), Web: strings.Repeat("d", 64)},
		},
	}
}

func TestJournalRequiresCanonicalExactReview(t *testing.T) {
	j := journalFixture()
	content, err := j.encode()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeJournal(content, j.ReviewSHA256); err != nil || got != j {
		t.Fatalf("round trip = %#v, %v", got, err)
	}
	for _, invalid := range [][]byte{
		bytes.Replace(content, []byte("{"), []byte("{\"decision\":\"rollback\","), 1),
		bytes.Replace(content, []byte("{"), []byte("{\"unknown\":true,"), 1),
		append(append([]byte(nil), content...), ' '),
		content[:len(content)-1],
		bytes.Repeat([]byte(" "), maxJournalBytes+1),
	} {
		if got, err := decodeJournal(invalid, j.ReviewSHA256); err == nil {
			t.Fatalf("accepted noncanonical journal, got %#v", got)
		}
	}
	if _, err := decodeJournal(content, strings.Repeat("3", 64)); err == nil {
		t.Fatal("accepted journal under a different review")
	}
}

func TestJournalRejectsInvalidIdentityOrScope(t *testing.T) {
	for _, invalidate := range []func(*Journal){
		func(j *Journal) { j.Version++ },
		func(j *Journal) { j.ID = "../../receipt" },
		func(j *Journal) { j.ReviewSHA256 = strings.Repeat("A", 64) },
		func(j *Journal) { j.Decision = "defer" },
		func(j *Journal) { j.Images.Prepared.Web = "" },
	} {
		j := journalFixture()
		invalidate(&j)
		if _, err := j.encode(); err == nil {
			t.Fatalf("accepted invalid journal: %#v", j)
		}
	}
}
