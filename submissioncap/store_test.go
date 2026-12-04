package submissioncap

import (
	"fmt"
	"os"
	"testing"

	"github.com/sweetrpg/common.go/logging"
	"github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
)

func TestMain(m *testing.M) {
	if os.Getenv("TEST_DB_URI") == "" {
		fmt.Fprintln(os.Stderr, "TEST_DB_URI is unset: these tests need a MongoDB, e.g. TEST_DB_URI=mongodb://localhost:27017/unit-tests")
		os.Exit(1)
	}
	_ = os.Setenv(constants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()
	os.Exit(m.Run())
}

func TestDefaultFallsBackWithoutEnvVar(t *testing.T) {
	t.Setenv(DefaultCapEnvVar, "")
	if got := Default(Volume); got != 25 {
		t.Errorf("Default(Volume) = %d, want 25", got)
	}
}

func TestDefaultReadsEnvVar(t *testing.T) {
	t.Setenv(DefaultCapEnvVar, "10")
	if got := Default(Volume); got != 10 {
		t.Errorf("Default(Volume) = %d, want 10", got)
	}
}

func TestDefaultIgnoresInvalidEnvVar(t *testing.T) {
	t.Setenv(DefaultCapEnvVar, "not-a-number")
	if got := Default(Volume); got != 25 {
		t.Errorf("Default(Volume) = %d, want 25 (fallback on invalid value)", got)
	}
}

func TestCapForFallsBackToDefaultWithoutOverride(t *testing.T) {
	t.Setenv(DefaultCapEnvVar, "")
	ctx := t.Context()

	got, err := CapFor(ctx, "user-no-override", Volume)
	if err != nil {
		t.Fatalf("CapFor() error = %v", err)
	}
	if got != 25 {
		t.Errorf("CapFor() = %d, want 25", got)
	}
}

func TestSetOverrideChangesOnlyThatUser(t *testing.T) {
	ctx := t.Context()

	if err := SetOverride(ctx, "user-override-1", Volume, 5); err != nil {
		t.Fatalf("SetOverride() error = %v", err)
	}

	got, err := CapFor(ctx, "user-override-1", Volume)
	if err != nil {
		t.Fatalf("CapFor() error = %v", err)
	}
	if got != 5 {
		t.Errorf("CapFor(user-override-1) = %d, want 5", got)
	}

	other, err := CapFor(ctx, "user-unaffected", Volume)
	if err != nil {
		t.Fatalf("CapFor() error = %v", err)
	}
	if other != Default(Volume) {
		t.Errorf("CapFor(user-unaffected) = %d, want %d (unaffected by another user's override)", other, Default(Volume))
	}
}

func TestClearOverrideRestoresDefault(t *testing.T) {
	ctx := t.Context()

	if err := SetOverride(ctx, "user-override-2", Volume, 3); err != nil {
		t.Fatalf("SetOverride() error = %v", err)
	}
	if err := ClearOverride(ctx, "user-override-2", Volume); err != nil {
		t.Fatalf("ClearOverride() error = %v", err)
	}

	got, err := CapFor(ctx, "user-override-2", Volume)
	if err != nil {
		t.Fatalf("CapFor() error = %v", err)
	}
	if got != Default(Volume) {
		t.Errorf("CapFor() after clear = %d, want %d", got, Default(Volume))
	}
}

func TestTypesHaveSeparateCaps(t *testing.T) {
	ctx := t.Context()
	if err := SetOverride(ctx, "user-typed", "publisher", 3); err != nil {
		t.Fatalf("SetOverride() error = %v", err)
	}
	t.Setenv(DefaultCapEnvVar+"_STUDIO", "7")
	for entityType, want := range map[string]int{"publisher": 3, "studio": 7, "license": 10, "person": 50, Volume: Default(Volume)} {
		if got, err := CapFor(ctx, "user-typed", entityType); err != nil || got != want {
			t.Errorf("CapFor(%s) = %d, %v, want %d", entityType, got, err, want)
		}
	}
}
