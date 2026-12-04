// Package submissioncap tracks the per-user override on how many pending (unapproved) proposed
// changes a submitter may have open at once - checked at volume edit session finalize time
// (durable-volume-editing task 5.1, sweetrpg/platform#38).
package submissioncap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const CollectionName = "submission_cap_overrides"

// DefaultCapEnvVar overrides the volume default. Other types use this name with the type
// appended, such as SUBMISSION_CAP_DEFAULT_PUBLISHER.
const DefaultCapEnvVar = "SUBMISSION_CAP_DEFAULT"

// Volume is the type an override applies to when none is named.
const Volume = "volume"

// Types lists the entity types that have a cap, in display order.
var Types = []string{Volume, "publisher", "studio", "license", "person"}

var defaultCaps = map[string]int{Volume: 25, "publisher": 10, "studio": 10, "license": 10, "person": 50}

// override is one user's cap override document for one type.
type override struct {
	ID  string `bson:"_id"`
	Cap int    `bson:"cap"`
}

// IsType reports whether entityType has a cap.
func IsType(entityType string) bool {
	_, ok := defaultCaps[entityType]
	return ok
}

// overrideID keeps volume overrides under the bare user ID, so documents written before types
// existed are volume overrides with no migration.
func overrideID(userID, entityType string) string {
	if entityType == Volume {
		return userID
	}
	return userID + "/" + entityType
}

// Default returns the platform-wide cap for entityType: its env var if set to a non-negative
// integer, otherwise the built-in value.
func Default(entityType string) int {
	name := DefaultCapEnvVar
	if entityType != Volume {
		name += "_" + strings.ToUpper(entityType)
	}
	if parsed, err := strconv.Atoi(os.Getenv(name)); err == nil && parsed >= 0 {
		return parsed
	}
	return defaultCaps[entityType]
}

// CapFor returns userID's effective cap for entityType.
func CapFor(ctx context.Context, userID, entityType string) (int, error) {
	o, err := GetOverride(ctx, userID, entityType)
	if err != nil {
		return 0, err
	}
	if o == nil {
		return Default(entityType), nil
	}
	return *o, nil
}

// byID matches one document by ID. $eq keeps a request-supplied ID a literal value.
func byID(id string) bson.D {
	return bson.D{{Key: "_id", Value: bson.D{{Key: "$eq", Value: id}}}}
}

// GetOverride returns userID's override for entityType, or nil if none is set.
func GetOverride(ctx context.Context, userID, entityType string) (*int, error) {
	var doc override
	err := database.Db.Collection(CollectionName).FindOne(ctx, byID(overrideID(userID, entityType))).Decode(&doc)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil
		}
		return nil, fmt.Errorf("submissioncap: get override for %s: %w", userID, err)
	}
	return &doc.Cap, nil
}

// SetOverride sets userID's override for entityType, replacing any existing one.
func SetOverride(ctx context.Context, userID, entityType string, capValue int) error {
	id := overrideID(userID, entityType)
	filter := byID(id)
	update := bson.D{{Key: "$set", Value: override{ID: id, Cap: capValue}}}

	_, err := database.Db.Collection(CollectionName).UpdateOne(ctx, filter, update, options.Update().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("submissioncap: set override for %s: %w", userID, err)
	}
	return nil
}

// ClearOverride removes userID's override for entityType.
func ClearOverride(ctx context.Context, userID, entityType string) error {
	_, err := database.Db.Collection(CollectionName).DeleteOne(ctx, byID(overrideID(userID, entityType)))
	if err != nil {
		return fmt.Errorf("submissioncap: clear override for %s: %w", userID, err)
	}
	return nil
}
