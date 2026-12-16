package main

import (
	"encoding/base64"
	"errors"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
)

func loadToolResultProtector(envPath string) (*feishuaction.ResultProtector, error) {
	encoded, err := config.ResolveEnvValue(envPath, "ANYBOT_TOOL_RESULT_KEY")
	key, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if err != nil || decodeErr != nil || len(key) != 32 {
		return nil, errors.New("tool_result_key_invalid")
	}
	return feishuaction.NewResultProtector([]feishuaction.KeyConfig{{Version: 1, Key: key}})
}
