package schedule

import (
	"errors"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

const DefaultTimezone = "Asia/Shanghai"

type Cron struct {
	schedule cron.Schedule
	location *time.Location
	zone     string
}

func ParseCron(expression, timezone string) (Cron, error) {
	expression = strings.TrimSpace(expression)
	if timezone == "" {
		timezone = DefaultTimezone
	}
	if expression == "" || len(strings.Fields(expression)) != 5 || strings.HasPrefix(expression, "@") || strings.Contains(expression, "TZ=") {
		return Cron{}, errors.New("schedule_cron_invalid")
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return Cron{}, errors.New("schedule_timezone_invalid")
	}
	parsed, err := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow).Parse(expression)
	if err != nil {
		return Cron{}, errors.New("schedule_cron_invalid")
	}
	return Cron{schedule: parsed, location: location, zone: timezone}, nil
}

func (c Cron) Next(after time.Time) time.Time {
	if c.schedule == nil || c.location == nil {
		return time.Time{}
	}
	return c.schedule.Next(after.In(c.location)).UTC()
}

func (c Cron) Timezone() string { return c.zone }
