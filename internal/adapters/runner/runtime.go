package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
)

func VerifyRuntime(p domain.Profile) error {
	raw, err := os.ReadFile(p.RuntimeExecutable)
	if err != nil {
		return errors.New("runtime_unavailable")
	}
	hash := sha256.Sum256(raw)
	if hex.EncodeToString(hash[:]) != p.RuntimeSHA256 {
		return errors.New("runtime_identity_mismatch")
	}
	return nil
}
func (c *Client) Alive() bool {
	select {
	case <-c.readDone:
		return false
	case <-c.done:
		return false
	default:
		return true
	}
}
