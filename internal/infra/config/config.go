package config

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/spf13/viper"
)

type Config struct {
	Server   ServerConfig    `mapstructure:"server"`
	Database DatabaseConfig  `mapstructure:"database"`
	JWT      JWTConfig       `mapstructure:"jwt"`
	Auth     AuthConfig      `mapstructure:"auth"`
	Log      LogConfig       `mapstructure:"log"`
	CORS     CORSConfig      `mapstructure:"cors"`
	I18n     I18nConfig      `mapstructure:"i18n"`
	Boot     BootstrapConfig `mapstructure:"bootstrap"`
	Vault    VaultConfig     `mapstructure:"vault"`
	Assets   AssetsConfig    `mapstructure:"assets"`
}

type ServerConfig struct {
	Host            string        `mapstructure:"host"`
	Port            int           `mapstructure:"port"`
	ReadTimeout     time.Duration `mapstructure:"read_timeout"`
	WriteTimeout    time.Duration `mapstructure:"write_timeout"`
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout"`
	// TrustedProxies lists proxy IPs/CIDRs whose X-Forwarded-For is honored
	// for client IPs (login rate limit, audit). Empty trusts no proxy.
	TrustedProxies []string `mapstructure:"trusted_proxies"`
	// WebDir serves the web UI from disk instead of the embedded build.
	WebDir string `mapstructure:"web_dir"`
}

type DatabaseConfig struct {
	Driver          string        `mapstructure:"driver"`
	DSN             string        `mapstructure:"dsn"`
	MaxOpenConns    int           `mapstructure:"max_open_conns"`
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`
}

type JWTConfig struct {
	Secret     string        `mapstructure:"secret"`
	AccessTTL  time.Duration `mapstructure:"access_ttl"`
	RefreshTTL time.Duration `mapstructure:"refresh_ttl"`
}

type AuthConfig struct {
	BcryptCost     int                  `mapstructure:"bcrypt_cost"`
	LoginRateLimit LoginRateLimitConfig `mapstructure:"login_rate_limit"`
}

type LoginRateLimitConfig struct {
	PerIP       int           `mapstructure:"per_ip"`
	PerUsername int           `mapstructure:"per_username"`
	Window      time.Duration `mapstructure:"window"`
	Block       time.Duration `mapstructure:"block"`
}

type LogConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
	Output string `mapstructure:"output"`
}

type CORSConfig struct {
	AllowedOrigins   []string `mapstructure:"allowed_origins"`
	AllowedMethods   []string `mapstructure:"allowed_methods"`
	AllowCredentials bool     `mapstructure:"allow_credentials"`
}

type I18nConfig struct {
	DefaultLang string   `mapstructure:"default_lang"`
	Supported   []string `mapstructure:"supported"`
}

type BootstrapConfig struct {
	AdminUsername string `mapstructure:"admin_username"`
	AdminEmail    string `mapstructure:"admin_email"`
}

type VaultConfig struct {
	MasterKey     string `mapstructure:"master_key"`
	MasterKeyFile string `mapstructure:"master_key_file"`
}

type AssetsConfig struct {
	SyncCron             string        `mapstructure:"sync_cron"`
	SyncStartupDelay     time.Duration `mapstructure:"sync_startup_delay"`
	SyncRunRetentionDays int           `mapstructure:"sync_run_retention_days"`
	AWSRequestTimeout    time.Duration `mapstructure:"aws_request_timeout"`
	RequestTimeout       time.Duration `mapstructure:"request_timeout"`
	SyncTimeout          time.Duration `mapstructure:"sync_timeout"`
	// ChangeRetentionDays bounds change records by recorded_at; 0 disables pruning.
	ChangeRetentionDays int `mapstructure:"change_retention_days"`
	// ChangeRecordsEnabled is the change-capture kill switch.
	ChangeRecordsEnabled bool `mapstructure:"change_records_enabled"`
}

func Load(path string) (*Config, error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetEnvPrefix("OPTIMUS")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	v.SetDefault("server.trusted_proxies", []string{})
	v.SetDefault("server.web_dir", "")
	v.SetDefault("assets.sync_cron", "*/15 * * * *")
	v.SetDefault("assets.sync_startup_delay", 30*time.Second)
	v.SetDefault("assets.sync_run_retention_days", 90)
	v.SetDefault("assets.aws_request_timeout", 30*time.Second)
	v.SetDefault("assets.request_timeout", 30*time.Second)
	v.SetDefault("assets.sync_timeout", 15*time.Minute)
	v.SetDefault("assets.change_retention_days", 180)
	v.SetDefault("assets.change_records_enabled", true)
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := v.Unmarshal(cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	if cfg.JWT.Secret != "" && len(cfg.JWT.Secret) < 32 {
		return nil, fmt.Errorf("jwt.secret too short: must be >= 32 bytes, got %d", len(cfg.JWT.Secret))
	}
	return cfg, nil
}

// ValidateStrict enforces that all sensitive fields are populated.
// Called at server startup but skipped in tests.
func (c *Config) ValidateStrict() error {
	if c.JWT.Secret == "" {
		return errors.New("jwt.secret is required (set OPTIMUS_JWT_SECRET)")
	}
	if len(c.JWT.Secret) < 32 {
		return errors.New("jwt.secret must be >= 32 bytes")
	}
	if c.Database.DSN == "" {
		return errors.New("database.dsn is required")
	}
	for _, raw := range c.Server.TrustedProxies {
		if !validIPOrCIDR(strings.TrimSpace(raw)) {
			return fmt.Errorf("server.trusted_proxies contains invalid IP or CIDR %q", raw)
		}
	}
	if strings.TrimSpace(c.Assets.SyncCron) == "" {
		return errors.New("assets.sync_cron is required")
	}
	if _, err := cron.ParseStandard(c.Assets.SyncCron); err != nil {
		return fmt.Errorf("assets.sync_cron is invalid: %w", err)
	}
	if c.Assets.SyncStartupDelay < 0 {
		return errors.New("assets.sync_startup_delay must be >= 0")
	}
	if c.Assets.SyncRunRetentionDays <= 0 {
		return errors.New("assets.sync_run_retention_days must be > 0")
	}
	if c.Assets.RequestTimeout <= 0 {
		return errors.New("assets.request_timeout must be > 0")
	}
	if c.Assets.SyncTimeout <= 0 {
		return errors.New("assets.sync_timeout must be > 0")
	}
	if c.Assets.AWSRequestTimeout <= 0 {
		return errors.New("assets.aws_request_timeout must be > 0")
	}
	if c.Assets.ChangeRetentionDays < 0 || c.Assets.ChangeRetentionDays > 36500 {
		return errors.New("assets.change_retention_days must be between 0 and 36500")
	}
	// Pruning deletes whole closed rounds by their newest run; retention must
	// outlast two round timeouts (days x 24h > 2 x timeout, compared as
	// timeout >= days x 12h). Days beyond the guard would overflow and exceed
	// every representable timeout.
	const maxRetentionDays = int(math.MaxInt64 / int64(12*time.Hour))
	if c.Assets.SyncRunRetentionDays < maxRetentionDays &&
		c.Assets.SyncTimeout >= time.Duration(c.Assets.SyncRunRetentionDays)*12*time.Hour {
		return errors.New("assets.sync_run_retention_days must exceed twice assets.sync_timeout")
	}
	return nil
}

func validIPOrCIDR(s string) bool {
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	_, err := netip.ParsePrefix(s)
	return err == nil
}

// ValidateForMigrate enforces only DB connectivity. JWT secret is irrelevant
// to schema migrations and forcing it would require operators to set a dummy
// value in the migrate service env.
func (c *Config) ValidateForMigrate() error {
	if c.Database.DSN == "" {
		return errors.New("database.dsn is required")
	}
	return nil
}
