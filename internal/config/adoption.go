package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// AdoptionHeader is the small startup contract shared with the offline tool.
// The full private manifest also contains inventory and backup evidence.
type AdoptionHeader struct {
	MigrationID            string `json:"migration_id"`
	Database               string `json:"database"`
	BaselineDigest         string `json:"baseline_digest"`
	ConfigDigest           string `json:"config_digest"`
	Phase                  string `json:"phase"`
	VerificationGeneration string `json:"verification_generation,omitempty"`
}

func ReadAdoption(path string) (AdoptionHeader, error) {
	var h AdoptionHeader
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &h) != nil || h.MigrationID == "" || !databaseName.MatchString(h.Database) {
		return h, errors.New("adoption_manifest_invalid")
	}
	return h, nil
}

func FileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// LoadForMigration is restricted to the explicitly targeted offline command.
// Normal runtime validates an explicitly supplied manifest. Fresh installations
// are checked against an empty/owned schema by storage before any DDL.
func LoadForMigration(path, env string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, errors.New("configuration_unavailable")
	}
	return parseScope(raw, path, env, true)
}

func adoptionTarget(c *Database, path string, migration bool) error {
	if c.AdoptionManifest != "" && !filepath.IsAbs(c.AdoptionManifest) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		c.AdoptionManifest = filepath.Join(filepath.Dir(absolute), c.AdoptionManifest)
	}
	if migration || c.AdoptionManifest == "" {
		return nil
	}
	h, err := ReadAdoption(c.AdoptionManifest)
	if err != nil || h.Database != c.Name {
		return errors.New("database_target_requires_matching_adoption_manifest")
	}
	return nil
}
