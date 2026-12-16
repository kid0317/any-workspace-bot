package config

import (
	"testing"
	"time"
)

func TestVoiceConfigurationReferencesCredentialsWithoutChangingTaskBudgets(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "fixture")
	p, e := fixture(t, "", validYAML+"voice_output:\n  enabled: true\n  provider: baidu\n  credential_ref: BAIDU_API_KEY\n  voice: '5003'\n")
	c, err := Load(p, e)
	if err != nil {
		t.Fatal(err)
	}
	if !c.VoiceOutput.Enabled || c.VoiceOutput.Timeout != 90*time.Second || c.Timeouts.Run != 5*time.Hour {
		t.Fatal(c.VoiceOutput, c.Timeouts)
	}
}
