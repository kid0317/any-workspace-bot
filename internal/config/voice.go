package config

import (
	"fmt"
	"time"
)

type VoiceOutput struct {
	Enabled       bool          `yaml:"enabled"`
	Provider      string        `yaml:"provider"`
	CredentialRef string        `yaml:"credential_ref"`
	Voice         string        `yaml:"voice"`
	Timeout       time.Duration `yaml:"timeout"`
	FFmpeg        string        `yaml:"ffmpeg"`
	FFprobe       string        `yaml:"ffprobe"`
}

func (v *VoiceOutput) defaults() error {
	if v.Provider == "" {
		v.Provider = "baidu"
	}
	if v.CredentialRef == "" {
		v.CredentialRef = "BAIDU_API_KEY"
	}
	if v.Voice == "" {
		v.Voice = "5003"
	}
	if v.Timeout == 0 {
		v.Timeout = 90 * time.Second
	}
	if v.FFmpeg == "" {
		v.FFmpeg = "ffmpeg"
	}
	if v.FFprobe == "" {
		v.FFprobe = "ffprobe"
	}
	if v.Enabled && (v.Provider != "baidu" || !environmentName.MatchString(v.CredentialRef) || v.Timeout < time.Second || v.Timeout > 10*time.Minute) {
		return fmt.Errorf("voice_output configuration invalid")
	}
	return nil
}
