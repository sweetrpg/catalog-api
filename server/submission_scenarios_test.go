package server

import (
	"context"
	"net/http"
	"testing"

	"go.mongodb.org/mongo-driver/bson"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/vocabularies"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/mongodb.go/database"
)

func TestSubmissionCapsAreIndependentPerType(t *testing.T) {
	r := newCreateRouter(t, authz.RoleSubmitter)
	gatedCap(t, 0) // no publisher slots left
	t.Setenv("SUBMISSION_CAP_DEFAULT_STUDIO", "100000")

	if rec := doPost(t, r, "/studios", map[string]any{"name": "Other Type"}); rec.Code != http.StatusAccepted {
		t.Fatalf("studio create at the publisher cap = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTwoSubmittersMayProposeOneName(t *testing.T) {
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	t.Setenv("SUBMISSION_GATING", gatingOn)
	theirs, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Same Name Press"}, "auth0|other-owner")
	if err != nil {
		t.Fatal(err)
	}

	rec := doPost(t, newCreateRouter(t, authz.RoleSubmitter), "/publishers", map[string]any{"name": "Same Name Press"})

	var mine pendingCreateResponse
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	decodeBody(t, rec, &mine)
	if mine.ID == *theirs {
		t.Fatalf("create answered with the other submitter's record %s", mine.ID)
	}
}

// refuseContributions makes every contribution write fail until the test ends.
func refuseContributions(t *testing.T) {
	t.Helper()
	// The collection must exist before its validator can change.
	_ = database.Db.CreateCollection(t.Context(), "contributions")
	validate := func(ctx context.Context, validator bson.D) error {
		return database.Db.RunCommand(ctx, bson.D{{Key: "collMod", Value: "contributions"},
			{Key: "validator", Value: validator}}).Err()
	}
	if err := validate(t.Context(), bson.D{{Key: "refused", Value: true}}); err != nil {
		t.Fatalf("add validator: %v", err)
	}
	t.Cleanup(func() {
		if err := validate(context.Background(), bson.D{}); err != nil {
			t.Errorf("remove validator: %v", err)
		}
	})
}

func TestCreateKeepsTheVolumeWhenACreditFails(t *testing.T) {
	person := seedPerson(t, "Unsaved Author")
	if _, err := vocabularies.Add(t.Context(), vocabularies.TypeContributionType, "Author"); err != nil {
		t.Fatal(err)
	}
	deps := newTestDeps(t, []string{authz.RoleEditor})
	refuseContributions(t)

	rec := doPost(t, deps.Router, "/volumes", map[string]any{"title": "Half Saved",
		"credits": []map[string]string{{"personId": person, "contributionType": "Author"}}})

	if rec.Code != http.StatusCreated || rec.Header().Get("X-Missing-Credit") != person+":Author" {
		t.Fatalf("create = %d, missing = %q, body: %s", rec.Code, rec.Header().Get("X-Missing-Credit"), rec.Body.String())
	}
}
