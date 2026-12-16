package schedule

import (
	"testing"
	"time"
)

func TestOwnerRequiresTrustedAppChannelAndActor(t *testing.T) {
	valid := Owner{AppID: "app-1", ChatGroupID: "channel-1", OpenID: "ou-owner"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []Owner{
		{ChatGroupID: valid.ChatGroupID, OpenID: valid.OpenID},
		{AppID: valid.AppID, OpenID: valid.OpenID},
		{AppID: valid.AppID, ChatGroupID: valid.ChatGroupID},
	} {
		if err := invalid.Validate(); err == nil {
			t.Fatalf("invalid owner accepted: %#v", invalid)
		}
	}
}

func TestFiveFieldCronUsesExplicitIANAZoneAndReturnsUTC(t *testing.T) {
	cron, err := ParseCron("30 9 * * 1-5", "Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	after := time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)
	next := cron.Next(after)
	if want := time.Date(2026, 12, 14, 1, 30, 0, 0, time.UTC); !next.Equal(want) {
		t.Fatalf("next=%s want=%s", next, want)
	}
	if next.Location() != time.UTC {
		t.Fatalf("next location=%s", next.Location())
	}
}

func TestCronRejectsMacrosEmbeddedZonesAndInvalidTimezone(t *testing.T) {
	for _, test := range []struct{ expression, timezone string }{
		{"@daily", "Asia/Shanghai"},
		{"CRON_TZ=UTC 0 1 * * *", "Asia/Shanghai"},
		{"0 1 * *", "Asia/Shanghai"},
		{"0 1 * * *", "Mars/Olympus"},
	} {
		if _, err := ParseCron(test.expression, test.timezone); err == nil {
			t.Fatalf("invalid cron accepted: %#v", test)
		}
	}
}
