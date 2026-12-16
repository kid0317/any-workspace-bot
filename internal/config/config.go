// Package config loads explicit local configuration without executing env files.
package config

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"gopkg.in/yaml.v3"
)

const DevelopmentDatabase = "any_workspace_bot_dev"

type Config struct {
	Server              Server                        `yaml:"server"`
	Database            Database                      `yaml:"database"`
	Logging             Logging                       `yaml:"logging"`
	Runtime             Runtime                       `yaml:"runtime"`
	EngineProfiles      map[string]domain.Profile     `yaml:"engine_profiles"`
	ProviderConnections map[string]ProviderConnection `yaml:"provider_connections,omitempty"`
	AppProfiles         map[string]string             `yaml:"app_profiles"`
	ModelCatalog        map[string]ModelSpec          `yaml:"model_catalog"`
	Attachments         AttachmentSettings            `yaml:"attachments"`
	Schedule            ScheduleSettings              `yaml:"schedule"`
	Worker              WorkerSettings                `yaml:"worker"`
	Streaming           StreamingSettings             `yaml:"streaming"`
	Scripts             ScriptSettings                `yaml:"scripts"`
	Timeouts            Timeouts                      `yaml:"timeouts"`
	VoiceOutput         VoiceOutput                   `yaml:"voice_output"`
}
type ScheduleSettings struct {
	ScriptsEnabled           bool `yaml:"scripts_enabled"`
	TickIntervalMS           int  `yaml:"tick_interval_ms"`
	MisfireGraceSeconds      int  `yaml:"misfire_grace_seconds"`
	MaxEnabledTasksPerOwner  int  `yaml:"max_enabled_tasks_per_owner"`
	MaxEnabledTasksPerApp    int  `yaml:"max_enabled_tasks_per_app"`
	MaxPromptDispatchPerTick int  `yaml:"max_prompt_dispatch_per_tick"`
}
type AttachmentSettings struct {
	MaxResourceBytes int64         `yaml:"max_resource_bytes"`
	MaxMessageBytes  int64         `yaml:"max_message_bytes"`
	MaxItems         int           `yaml:"max_items"`
	Retention        time.Duration `yaml:"retention"`
}
type Server struct {
	Listen string `yaml:"listen"`
}
type Database struct {
	AdoptionManifest string `yaml:"adoption_manifest,omitempty"`
	Host             string `yaml:"host"`
	Port             int    `yaml:"port"`
	Name             string `yaml:"name"`
	User             string `yaml:"user"`
	PasswordEnv      string `yaml:"password_env"`
	Password         string `yaml:"-" json:"-"`
	MaxOpenConns     int    `yaml:"max_open_conns"`
	MaxIdleConns     int    `yaml:"max_idle_conns"`
}
type Logging struct {
	Directory      string `yaml:"directory"`
	Level          string `yaml:"level"`
	MaxBytes       int64  `yaml:"max_bytes"`
	RetentionFiles int    `yaml:"retention_files"`
}
type Runtime struct {
	Mode       string        `yaml:"mode"`
	ObserveFor time.Duration `yaml:"observe_for"`
}

var environmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var databaseName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

// ReadEnvFile uses literal KEY=value assignments, with optional outer quotes.
// It does not expand variables, escapes, command substitutions, or shell code.
func ReadEnvFile(path string) (map[string]string, error) {
	values := make(map[string]string)
	if path == "" {
		return values, nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("environment file unavailable")
	}
	if len(body) > 1024*1024 {
		return nil, fmt.Errorf("environment file too large")
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if !ok || !environmentName.MatchString(key) || strings.ContainsRune(value, 0) {
			return nil, fmt.Errorf("invalid environment assignment")
		}
		if strings.HasPrefix(value, "'") || strings.HasPrefix(value, "\"") {
			quote := value[0]
			if len(value) < 2 || value[len(value)-1] != quote {
				return nil, fmt.Errorf("invalid environment quoting")
			}
			value = value[1 : len(value)-1]
		}
		values[key] = value
	}
	return values, nil
}

// ResolveEnvValue prefers the existing process environment, including an explicit
// empty value, over the file. It never changes the process environment.
func ResolveEnvValue(envFile, name string) (string, error) {
	if !environmentName.MatchString(name) {
		return "", fmt.Errorf("invalid environment reference")
	}
	values, err := ReadEnvFile(envFile)
	if err != nil {
		return "", err
	}
	if value, ok := os.LookupEnv(name); ok {
		return value, nil
	}
	return values[name], nil
}

func Load(path, envFile string) (Config, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("configuration unavailable")
	}
	return parse(body, path, envFile)
}
func parse(body []byte, path, envFile string) (Config, error) {
	return parseScope(body, path, envFile, false)
}
func parseScope(body []byte, path, envFile string, migration bool) (Config, error) {
	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader(body))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("invalid configuration format")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("multiple configuration documents are not supported")
	}
	if cfg.Server.Listen == "" {
		cfg.Server.Listen = "127.0.0.1:18080"
	}
	if err := cfg.Timeouts.defaults(); err != nil {
		return Config{}, err
	}
	if err := cfg.VoiceOutput.defaults(); err != nil {
		return Config{}, err
	}
	host, port, err := net.SplitHostPort(cfg.Server.Listen)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number < 1 || number > 65535 || (host != "127.0.0.1" && host != "::1" && host != "localhost") {
		return Config{}, fmt.Errorf("server.listen must be a loopback host and valid port")
	}
	if err := loadDatabase(&cfg.Database, envFile); err != nil {
		return Config{}, err
	}
	if err := adoptionTarget(&cfg.Database, path, migration); err != nil {
		return Config{}, err
	}
	if cfg.Logging.Directory == "" {
		cfg.Logging.Directory = "logs"
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return Config{}, fmt.Errorf("configuration location invalid")
	}
	if !filepath.IsAbs(cfg.Logging.Directory) {
		cfg.Logging.Directory = filepath.Join(filepath.Dir(absolute), cfg.Logging.Directory)
	}
	if cfg.Logging.Level == "" {
		cfg.Logging.Level = "info"
	}
	if cfg.Logging.Level != "debug" && cfg.Logging.Level != "info" && cfg.Logging.Level != "warn" && cfg.Logging.Level != "error" {
		return Config{}, fmt.Errorf("logging level invalid")
	}
	if cfg.Logging.MaxBytes == 0 {
		cfg.Logging.MaxBytes = 10 * 1024 * 1024
	}
	if cfg.Logging.RetentionFiles == 0 {
		cfg.Logging.RetentionFiles = 5
	}
	if cfg.Logging.MaxBytes < 1024 || cfg.Logging.RetentionFiles < 1 || cfg.Logging.RetentionFiles > 100 {
		return Config{}, fmt.Errorf("logging limits invalid")
	}
	if cfg.Runtime.Mode == "" {
		cfg.Runtime.Mode = "db-only"
	}
	if cfg.Attachments.MaxResourceBytes == 0 {
		cfg.Attachments.MaxResourceBytes = 30_000_000
	}
	if cfg.Attachments.MaxMessageBytes == 0 {
		cfg.Attachments.MaxMessageBytes = 30_000_000
	}
	if cfg.Attachments.MaxItems == 0 {
		cfg.Attachments.MaxItems = 4
	}
	if cfg.Attachments.Retention == 0 {
		cfg.Attachments.Retention = 7 * 24 * time.Hour
	}
	if cfg.Attachments.MaxResourceBytes < 1 || cfg.Attachments.MaxMessageBytes < 1 || cfg.Attachments.MaxItems < 1 || cfg.Attachments.Retention < time.Second {
		return Config{}, fmt.Errorf("attachment configuration invalid")
	}
	if cfg.Runtime.Mode != "db-only" && cfg.Runtime.Mode != "observe" && cfg.Runtime.Mode != "chat" {
		return Config{}, fmt.Errorf("runtime mode invalid")
	}
	if cfg.Runtime.ObserveFor < 0 {
		return Config{}, fmt.Errorf("observation duration must be nonnegative")
	}
	if cfg.Runtime.Mode != "observe" && cfg.Runtime.ObserveFor != 0 {
		return Config{}, fmt.Errorf("observation window requires observe mode")
	}
	if err := cfg.runtimeDefaults(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// LoadLegacyDatabase deliberately decodes only the old database mapping. It
// neither imports old application code nor validates unrelated legacy features.
func LoadLegacyDatabase(path, envFile string) (Database, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return Database{}, fmt.Errorf("source configuration unavailable")
	}
	var raw struct {
		Database Database `yaml:"database"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(body))
	if decoder.Decode(&raw) != nil {
		return Database{}, fmt.Errorf("source database configuration invalid")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return Database{}, fmt.Errorf("source database configuration invalid")
	}
	if err := loadDatabase(&raw.Database, envFile); err != nil {
		return Database{}, err
	}
	return raw.Database, nil
}
func loadDatabase(db *Database, envFile string) error {
	if IsSystemDatabase(db.Name) {
		return fmt.Errorf("system database is not an application target")
	}
	if db.Port == 0 {
		db.Port = 3306
	}
	if db.MaxOpenConns == 0 {
		db.MaxOpenConns = 10
	}
	if db.MaxIdleConns == 0 {
		db.MaxIdleConns = 5
	}
	if db.Host == "" || strings.ContainsAny(db.Host, " \t\r\n/@?\\") || db.User == "" || strings.ContainsAny(db.User, "\r\n\x00") || !databaseName.MatchString(db.Name) || db.Port < 1 || db.Port > 65535 {
		return fmt.Errorf("database connection fields invalid")
	}
	if db.MaxOpenConns < 1 || db.MaxIdleConns < 0 || db.MaxIdleConns > db.MaxOpenConns {
		return fmt.Errorf("database pool limits invalid")
	}
	password, err := ResolveEnvValue(envFile, db.PasswordEnv)
	if err != nil {
		return err
	}
	if password == "" {
		return fmt.Errorf("database password environment is missing")
	}
	db.Password = password
	return nil
}

func IsSystemDatabase(name string) bool {
	switch strings.ToLower(name) {
	case "mysql", "sys", "information_schema", "performance_schema":
		return true
	}
	return false
}
func (c Config) Endpoint() string { return "http://" + c.Server.Listen }
func (c Config) Secrets() []string {
	if c.Database.Password == "" {
		return nil
	}
	return []string{c.Database.Password}
}
