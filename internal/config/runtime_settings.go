package config

import (
	"errors"
	"path/filepath"
)

type WorkerSettings struct {
	MaxWorkers int `yaml:"max_workers"`
	QueueDepth int `yaml:"queue_depth"`
}
type StreamingSettings struct {
	UpdateIntervalMS        int `yaml:"update_interval_ms"`
	CompanionSegmentDelayMS int `yaml:"companion_segment_delay_ms"`
}
type ScriptSettings struct {
	ShellPath      string `yaml:"shell_path"`
	MaxOutputBytes int64  `yaml:"max_output_bytes"`
	MaxConcurrent  int    `yaml:"max_concurrent"`
}

func (c *Config) runtimeDefaults() error {
	if c.Worker.MaxWorkers == 0 {
		c.Worker.MaxWorkers = 20
	}
	if c.Worker.QueueDepth == 0 {
		c.Worker.QueueDepth = 64
	}
	if c.Streaming.UpdateIntervalMS == 0 {
		c.Streaming.UpdateIntervalMS = 1000
	}
	if c.Streaming.CompanionSegmentDelayMS == 0 {
		c.Streaming.CompanionSegmentDelayMS = 400
	}
	if c.Schedule.TickIntervalMS == 0 {
		c.Schedule.TickIntervalMS = 1000
	}
	if c.Schedule.MisfireGraceSeconds == 0 {
		c.Schedule.MisfireGraceSeconds = 60
	}
	if c.Schedule.MaxEnabledTasksPerOwner == 0 {
		c.Schedule.MaxEnabledTasksPerOwner = 100
	}
	if c.Schedule.MaxEnabledTasksPerApp == 0 {
		c.Schedule.MaxEnabledTasksPerApp = 1000
	}
	if c.Schedule.MaxPromptDispatchPerTick == 0 {
		c.Schedule.MaxPromptDispatchPerTick = 20
	}
	if c.Scripts.ShellPath == "" {
		c.Scripts.ShellPath = "/bin/sh"
	}
	if c.Scripts.MaxOutputBytes == 0 {
		c.Scripts.MaxOutputBytes = 24 * 1024
	}
	if c.Scripts.MaxConcurrent == 0 {
		c.Scripts.MaxConcurrent = 1
	}
	if c.Worker.MaxWorkers < 1 || c.Worker.QueueDepth < 1 || c.Streaming.UpdateIntervalMS < 1 || c.Streaming.CompanionSegmentDelayMS < 1 || c.Streaming.CompanionSegmentDelayMS > 2000 || c.Schedule.TickIntervalMS < 1 || c.Schedule.MisfireGraceSeconds < 1 || c.Schedule.MaxEnabledTasksPerOwner < 1 || c.Schedule.MaxEnabledTasksPerApp < 1 || c.Schedule.MaxPromptDispatchPerTick < 1 || !filepath.IsAbs(c.Scripts.ShellPath) || c.Scripts.MaxOutputBytes < 1 || c.Scripts.MaxConcurrent < 1 {
		return errors.New("runtime_settings_invalid")
	}
	return nil
}
