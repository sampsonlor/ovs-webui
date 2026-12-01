package evidence

import (
	"database/sql"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
)

func TestSearchRetainedAuthorizesBeforeMatchAndCount(t *testing.T) {
	db := database(t)
	claims := principal()
	claims.Capabilities = []string{"jobs.read", "configuration.validate"}
	var owned, hidden, foreign Job
	write(t, db, func(tx *sql.Tx) error {
		for _, row := range []struct {
			job               *Job
			owner, capability string
		}{{&owned, claims.PrincipalID, "configuration.validate"},
			{&hidden, claims.PrincipalID, "openflow.read"}, {&foreign, repository.NewID(), "configuration.validate"}} {
			job, err := CreateJob(ctx, tx, Job{Owner: row.owner, Operation: "createValidation", Capability: row.capability})
			if err != nil {
				return err
			}
			*row.job = job
		}
		return nil
	})
	now := time.Now().UTC()
	hits, groups, err := SearchRetained(ctx, db, claims, "createvalidation", "", now)
	if err != nil || len(hits) != 1 || len(groups) != 1 || hits[0].ID != owned.ID || hits[0].Reference.Kind != "job" ||
		groups[0].Matched != 1 || groups[0].Availability != "complete" || groups[0].Truncated {
		t.Fatalf("foreign jobs or withheld evidence affected hits and coverage: %v %v %v", hits, groups, err)
	}
	for _, q := range []string{hidden.ID, foreign.ID, claims.PrincipalID} {
		hits, groups, err = SearchRetained(ctx, db, claims, q, "job", now)
		if err != nil || len(hits) != 0 || len(groups) != 1 || groups[0].Matched != 0 {
			t.Fatalf("search matched an unauthorized target or actor: %v %v %v", hits, groups, err)
		}
	}
	for _, kind := range []string{"event", "audit"} {
		hits, groups, err = SearchRetained(ctx, db, claims, "create", kind, now)
		if err != nil || len(hits) != 0 || len(groups) != 0 {
			t.Fatalf("denied %s leaked coverage: %v %v %v", kind, hits, groups, err)
		}
	}
}
