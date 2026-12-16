package storage

import (
	"context"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/config"
)

// ValidateAdoption runs before any Receiver/Scheduler is constructed. Ordinary
// profile changes after activation follow the existing lifecycle rules.
func (s *Store) ValidateAdoption(ctx context.Context, configPath string, verifyOnly bool) error {
	s.AdoptionNeedsActivation = false
	if s.database.AdoptionManifest == "" {
		return nil
	}
	h, err := config.ReadAdoption(s.database.AdoptionManifest)
	if err != nil || h.Database != s.database.Name {
		return errors.New("adoption_target_mismatch")
	}
	var phase, baseline, frozenConfig, generation string
	if err = s.DB.QueryRowContext(ctx, `SELECT phase,baseline_digest,config_digest,verified_generation FROM awb_adoptions WHERE migration_id=? AND database_name=?`, h.MigrationID, h.Database).Scan(&phase, &baseline, &frozenConfig, &generation); err != nil {
		return errors.New("adoption_state_unavailable")
	}
	if baseline != h.BaselineDigest || frozenConfig != h.ConfigDigest {
		return errors.New("adoption_baseline_mismatch")
	}
	if phase == "activated" {
		return nil
	}
	digest, err := config.FileDigest(configPath)
	if err != nil || digest != frozenConfig {
		return errors.New("adoption_config_changed")
	}
	if verifyOnly {
		if phase != "applied" {
			return errors.New("adoption_not_applied")
		}
		s.MigrationID = h.MigrationID
		return nil
	}
	if phase != "verified" || h.Phase != "verified" || generation == "" || generation != h.VerificationGeneration {
		return errors.New("adoption_verification_required")
	}
	s.AdoptionNeedsActivation = true
	return nil
}

// ActivateAdoption is called only after successful service startup. A failed
// startup keeps the verified gate in force on the next attempt.
func (s *Store) ActivateAdoption(ctx context.Context) error {
	if s.database.AdoptionManifest == "" {
		return nil
	}
	h, err := config.ReadAdoption(s.database.AdoptionManifest)
	if err != nil {
		return err
	}
	result, err := s.DB.ExecContext(ctx, `UPDATE awb_adoptions SET phase='activated' WHERE migration_id=? AND phase IN ('verified','activated')`, h.MigrationID)
	if err != nil {
		return errors.New("adoption_activation_failed")
	}
	_, err = result.RowsAffected()
	var phase string
	if err == nil {
		err = s.DB.QueryRowContext(ctx, `SELECT phase FROM awb_adoptions WHERE migration_id=?`, h.MigrationID).Scan(&phase)
	}
	if err != nil || phase != "activated" {
		return errors.New("adoption_activation_failed")
	}
	s.AdoptionNeedsActivation = false
	return nil
}
