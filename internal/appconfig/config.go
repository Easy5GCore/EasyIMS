// Package appconfig loads the EasyIMS management-plane configuration from
// /etc/easyims/easyims.yaml (or EASYIMS_CONFIG), with environment overrides.
//
// This file configures EasyIMS itself (listen addresses, database, agent
// socket). IMS component configuration lives in the components' own files
// and is managed by the configuration engine.
package appconfig

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
)

// DefaultPath is the default configuration file location.
const DefaultPath = "/etc/easyims/easyims.yaml"

// Config is the management-plane configuration.
type Config struct {
	// HTTP is the UI/API listener.
	HTTP HTTP `yaml:"http"`
	// Database is the EasyIMS management database (MariaDB).
	Database Database `yaml:"database"`
	// Agent is the privileged agent connection.
	Agent Agent `yaml:"agent"`
	// Secrets configures the key-encryption key source.
	Secrets Secrets `yaml:"secrets"`
	// Log configures logging.
	Log Log `yaml:"log"`
	// Auth tunes authentication.
	Auth Auth `yaml:"auth"`
	// StateDir holds runtime state (snapshots, drafts cache).
	StateDir string `yaml:"state_dir"`
	// WebDir, if set, serves the UI from disk instead of the embedded build.
	WebDir string `yaml:"web_dir"`
}

// HTTP listener settings. Listen must be an explicit address: EasyIMS never
// binds 0.0.0.0/:: by default (brief §networking).
type HTTP struct {
	Listen   string `yaml:"listen"`
	TLSCert  string `yaml:"tls_cert"`
	TLSKey   string `yaml:"tls_key"`
	Insecure bool   `yaml:"insecure"` // plain HTTP; development only
}

// Database connection settings.
type Database struct {
	// Socket is the MariaDB Unix socket (preferred) or empty to use Address.
	Socket   string `yaml:"socket"`
	Address  string `yaml:"address"`
	Name     string `yaml:"name"`
	User     string `yaml:"user"`
	Password string `yaml:"password"` // only if not using socket auth
}

// Agent connection settings.
type Agent struct {
	Socket string `yaml:"socket"`
	// AllowedUIDs may connect to the agent (the easyims user's uid and root).
	AllowedUIDs []uint32 `yaml:"allowed_uids"`
}

// Secrets settings.
type Secrets struct {
	// KEKCredential is the systemd credential name holding the KEK.
	KEKCredential string `yaml:"kek_credential"`
	// KEKFile is a fallback file path (development only).
	KEKFile string `yaml:"kek_file"`
}

// Log settings.
type Log struct {
	Level string `yaml:"level"`
	JSON  bool   `yaml:"json"`
}

// Auth settings.
type Auth struct {
	SessionTTL      time.Duration `yaml:"session_ttl"`
	SessionIdle     time.Duration `yaml:"session_idle"`
	LoginRatePerMin int           `yaml:"login_rate_per_min"`
	LockoutAfter    int           `yaml:"lockout_after"`
	LockoutFor      time.Duration `yaml:"lockout_for"`
	CookieSecure    bool          `yaml:"cookie_secure"`
}

// Defaults returns the built-in defaults.
func Defaults() Config {
	return Config{
		HTTP:     HTTP{Listen: "127.0.0.1:8443", TLSCert: "/var/lib/easyims/tls/cert.pem", TLSKey: "/var/lib/easyims/tls/key.pem"},
		Database: Database{Socket: "/run/mysqld/mysqld.sock", Name: "easyims", User: "easyims"},
		Agent:    Agent{Socket: "/run/easyims/agent.sock", AllowedUIDs: []uint32{0}},
		Secrets:  Secrets{KEKCredential: "easyims-kek"},
		Log:      Log{Level: "info", JSON: true},
		Auth: Auth{
			SessionTTL:      12 * time.Hour,
			SessionIdle:     30 * time.Minute,
			LoginRatePerMin: 10,
			LockoutAfter:    10,
			LockoutFor:      15 * time.Minute,
			CookieSecure:    true,
		},
		StateDir: "/var/lib/easyims",
	}
}

// Load reads the file at path (if it exists) over the defaults, then applies
// EASYIMS_* environment overrides.
func Load(path string) (Config, error) {
	c := Defaults()
	if path == "" {
		path = os.Getenv("EASYIMS_CONFIG")
	}
	if path == "" {
		path = DefaultPath
	}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := yaml.Unmarshal(b, &c); err != nil {
			return c, fmt.Errorf("parse %s: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
		// defaults only
	default:
		return c, fmt.Errorf("read %s: %w", path, err)
	}
	applyEnv(&c)
	return c, c.Validate()
}

func applyEnv(c *Config) {
	set := func(key string, dst *string) {
		if v, ok := os.LookupEnv(key); ok {
			*dst = v
		}
	}
	set("EASYIMS_HTTP_LISTEN", &c.HTTP.Listen)
	set("EASYIMS_DB_SOCKET", &c.Database.Socket)
	set("EASYIMS_DB_ADDRESS", &c.Database.Address)
	set("EASYIMS_DB_NAME", &c.Database.Name)
	set("EASYIMS_DB_USER", &c.Database.User)
	set("EASYIMS_DB_PASSWORD", &c.Database.Password)
	set("EASYIMS_AGENT_SOCKET", &c.Agent.Socket)
	set("EASYIMS_KEK_FILE", &c.Secrets.KEKFile)
	set("EASYIMS_LOG_LEVEL", &c.Log.Level)
	set("EASYIMS_STATE_DIR", &c.StateDir)
	set("EASYIMS_WEB_DIR", &c.WebDir)
	if v, ok := os.LookupEnv("EASYIMS_HTTP_INSECURE"); ok {
		c.HTTP.Insecure = v == "1" || strings.EqualFold(v, "true")
		if c.HTTP.Insecure {
			c.Auth.CookieSecure = false
		}
	}
}

// Validate checks the configuration for unsafe or incomplete values.
func (c Config) Validate() error {
	var errs []error
	host := c.HTTP.Listen
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	if host == "" || host == "0.0.0.0" || host == "::" {
		errs = append(errs, fmt.Errorf("http.listen %q: an explicit address is required (wildcard binds are not allowed by default)", c.HTTP.Listen))
	}
	if !c.HTTP.Insecure && (c.HTTP.TLSCert == "" || c.HTTP.TLSKey == "") {
		errs = append(errs, errors.New("http.tls_cert and http.tls_key are required unless http.insecure is set (development only)"))
	}
	if c.Database.Name == "" || c.Database.User == "" {
		errs = append(errs, errors.New("database.name and database.user are required"))
	}
	if c.Database.Socket == "" && c.Database.Address == "" {
		errs = append(errs, errors.New("database.socket or database.address is required"))
	}
	if c.Agent.Socket == "" {
		errs = append(errs, errors.New("agent.socket is required"))
	}
	return errors.Join(errs...)
}
