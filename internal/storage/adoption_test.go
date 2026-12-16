package storage

import (
	"context"
	"encoding/json"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"os"
	"path/filepath"
	"testing"
)

func TestAdoptionBlocksNormalIntakeUntilVerifiedButAllowsExplicitVerification(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(configPath, []byte("frozen-config"), 0600); err != nil {
		t.Fatal(err)
	}
	digest, _ := config.FileDigest(configPath)
	h := config.AdoptionHeader{MigrationID: "migration", Database: "isolated_legacy", BaselineDigest: "baseline", ConfigDigest: digest, Phase: "applied"}
	raw, _ := json.Marshal(h)
	if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Store{DB: db, database: config.Database{Name: h.Database, AdoptionManifest: manifestPath}}
	for _, verification := range []bool{false, true} {
		mock.ExpectQuery("SELECT phase,baseline_digest").WithArgs(h.MigrationID, h.Database).WillReturnRows(sqlmock.NewRows([]string{"phase", "baseline_digest", "config_digest", "generation"}).AddRow("applied", "baseline", digest, ""))
		err = s.ValidateAdoption(context.Background(), configPath, verification)
		if verification && (err != nil || s.MigrationID != h.MigrationID) {
			t.Fatal("explicit verification rejected", err)
		}
		if !verification && err == nil {
			t.Fatal("unverified intake enabled")
		}
	}
	// Validation of an already verified generation performs no activation write.
	h.Phase = "verified"
	h.VerificationGeneration = "verified-generation"
	raw, _ = json.Marshal(h)
	if err = os.WriteFile(manifestPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT phase,baseline_digest").WithArgs(h.MigrationID, h.Database).WillReturnRows(sqlmock.NewRows([]string{"phase", "baseline_digest", "config_digest", "generation"}).AddRow("verified", "baseline", digest, "verified-generation"))
	if err = s.ValidateAdoption(context.Background(), configPath, false); err != nil {
		t.Fatal(err)
	}
	if !s.AdoptionNeedsActivation {
		t.Fatal("verified startup lost activation gate")
	}
	mock.ExpectQuery("SELECT phase,baseline_digest").WithArgs(h.MigrationID, h.Database).WillReturnRows(sqlmock.NewRows([]string{"phase", "baseline_digest", "config_digest", "generation"}).AddRow("verified", "baseline", digest, "different-generation"))
	if err = s.ValidateAdoption(context.Background(), configPath, false); err == nil {
		t.Fatal("stale verified manifest accepted")
	}
	mock.ExpectExec("UPDATE awb_adoptions SET phase='activated'").WithArgs(h.MigrationID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT phase FROM awb_adoptions").WithArgs(h.MigrationID).WillReturnRows(sqlmock.NewRows([]string{"phase"}).AddRow("activated"))
	if err = s.ActivateAdoption(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.AdoptionNeedsActivation {
		t.Fatal("successful activation retained first-start gate")
	}
	mock.ExpectQuery("SELECT phase,baseline_digest").WithArgs(h.MigrationID, h.Database).WillReturnRows(sqlmock.NewRows([]string{"phase", "baseline_digest", "config_digest", "generation"}).AddRow("activated", "baseline", digest, "verified-generation"))
	if err = s.ValidateAdoption(context.Background(), filepath.Join(dir, "later-edited-config"), false); err != nil || s.AdoptionNeedsActivation {
		t.Fatal("activated daily startup re-enabled frozen readiness gate", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
