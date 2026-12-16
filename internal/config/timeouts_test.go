package config

import (
	"os"
	"testing"
	"time"
)

func TestLongTaskBudgetsDefaultToFiveHoursAndCanBeConfigured(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "fixture")
	p, e := fixture(t, "", validYAML)
	c, err := Load(p, e)
	if err != nil {
		t.Fatal(err)
	}
	if c.Timeouts.Run != 5*time.Hour || c.Timeouts.ModelRequest != 5*time.Hour || c.Timeouts.Stop >= time.Minute {
		t.Fatal("long/control budgets mixed", c.Timeouts)
	}
	body := validYAML + "timeouts:\n  run: 7h\n  model_request: 6h\n"
	if err = os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(p, e)
	if err != nil || c.Timeouts.Run != 7*time.Hour || c.Timeouts.ModelRequest != 6*time.Hour {
		t.Fatal(c.Timeouts, err)
	}
	for _, bad := range []string{"run: -1s", "stop: 5h", "shutdown: 5h"} {
		if err = os.WriteFile(p, []byte(validYAML+"timeouts:\n  "+bad+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = Load(p, e); err == nil {
			t.Fatal("invalid timeout accepted", bad)
		}
	}
}

func TestTimeoutSavePreservesOtherConfigurationAndLiteralEnv(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "fixture")
	p, e := fixture(t, "", validYAML)
	originalEnv, err := os.ReadFile(e)
	if err != nil {
		t.Fatal(err)
	}
	before, err := Load(p, e)
	if err != nil {
		t.Fatal(err)
	}
	run := 7 * time.Hour
	after, err := SetLongTimeouts(p, e, &run, nil)
	if err != nil || after.Run != run || after.ModelRequest != 5*time.Hour {
		t.Fatal(after, err)
	}
	loaded, err := Load(p, e)
	if err != nil || loaded.Database != before.Database || loaded.Runtime != before.Runtime || loaded.Logging != before.Logging {
		t.Fatal("unrelated configuration changed", err)
	}
	actual, err := os.ReadFile(e)
	if err != nil || string(actual) != string(originalEnv) {
		t.Fatal("env changed")
	}
}
