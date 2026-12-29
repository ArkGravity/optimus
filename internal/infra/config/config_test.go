package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/config"
)

func TestLoad_DefaultsFromYAML(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.Equal(t, 8080, cfg.Server.Port)
	require.Equal(t, 15*time.Second, cfg.Server.ReadTimeout)
	require.Equal(t, "dev-only-jwt-secret-at-least-32-bytes", cfg.JWT.Secret)
	require.Equal(t, "info", cfg.Log.Level)
	require.Equal(t, []string{"zh-CN", "en-US"}, cfg.I18n.Supported)
	require.Equal(t, "*/15 * * * *", cfg.Assets.SyncCron)
	require.Equal(t, 30*time.Second, cfg.Assets.SyncStartupDelay)
	require.Equal(t, 90, cfg.Assets.SyncRunRetentionDays)
	require.Equal(t, 30*time.Second, cfg.Assets.AWSRequestTimeout)
	require.Equal(t, 30*time.Second, cfg.Assets.RequestTimeout)
	require.Equal(t, 15*time.Minute, cfg.Assets.SyncTimeout)
}

func TestLoad_AssetsDefaultsWhenBlockIsOmitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  port: 8080\n"), 0o600))

	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, "*/15 * * * *", cfg.Assets.SyncCron)
	require.Equal(t, 30*time.Second, cfg.Assets.SyncStartupDelay)
	require.Equal(t, 90, cfg.Assets.SyncRunRetentionDays)
	require.Equal(t, 30*time.Second, cfg.Assets.AWSRequestTimeout)
	require.Equal(t, 30*time.Second, cfg.Assets.RequestTimeout)
	require.Equal(t, 15*time.Minute, cfg.Assets.SyncTimeout)
}

func TestLoad_EnvOverride(t *testing.T) {
	t.Setenv("OPTIMUS_SERVER_PORT", "9090")
	t.Setenv("OPTIMUS_JWT_SECRET", "x_very_long_jwt_secret_for_testing_only_32+")
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.Equal(t, 9090, cfg.Server.Port)
	require.Equal(t, "x_very_long_jwt_secret_for_testing_only_32+", cfg.JWT.Secret)
}

func TestLoad_AssetsEnvOverride(t *testing.T) {
	t.Setenv("OPTIMUS_ASSETS_SYNC_CRON", "0 * * * *")
	t.Setenv("OPTIMUS_ASSETS_SYNC_STARTUP_DELAY", "5s")
	t.Setenv("OPTIMUS_ASSETS_SYNC_RUN_RETENTION_DAYS", "30")
	t.Setenv("OPTIMUS_ASSETS_AWS_REQUEST_TIMEOUT", "60s")
	t.Setenv("OPTIMUS_ASSETS_REQUEST_TIMEOUT", "20s")
	t.Setenv("OPTIMUS_ASSETS_SYNC_TIMEOUT", "25m")
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.Equal(t, "0 * * * *", cfg.Assets.SyncCron)
	require.Equal(t, 5*time.Second, cfg.Assets.SyncStartupDelay)
	require.Equal(t, 30, cfg.Assets.SyncRunRetentionDays)
	require.Equal(t, 60*time.Second, cfg.Assets.AWSRequestTimeout)
	require.Equal(t, 20*time.Second, cfg.Assets.RequestTimeout)
	require.Equal(t, 25*time.Minute, cfg.Assets.SyncTimeout)
}

func TestLoad_ServerProxyAndWebDirDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  port: 8080\n"), 0o600))
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Empty(t, cfg.Server.TrustedProxies)
	require.Empty(t, cfg.Server.WebDir)
}

func TestLoad_ServerProxyAndWebDirEnvOverride(t *testing.T) {
	t.Setenv("OPTIMUS_SERVER_TRUSTED_PROXIES", "10.0.0.0/8,192.168.1.10")
	t.Setenv("OPTIMUS_SERVER_WEB_DIR", "/srv/optimus/web")
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.Equal(t, []string{"10.0.0.0/8", "192.168.1.10"}, cfg.Server.TrustedProxies)
	require.Equal(t, "/srv/optimus/web", cfg.Server.WebDir)
}

func TestValidateStrict_TrustedProxies(t *testing.T) {
	cfg := validStrictConfig()
	cfg.Server.TrustedProxies = []string{"10.0.0.0/8", " 127.0.0.1 ", "::1"}
	require.NoError(t, cfg.ValidateStrict())
	cfg.Server.TrustedProxies = []string{"not-an-ip"}
	require.ErrorContains(t, cfg.ValidateStrict(), "server.trusted_proxies")
}

func TestLoad_RejectsShortJWTSecretWhenProvided(t *testing.T) {
	t.Setenv("OPTIMUS_JWT_SECRET", "tooshort")
	_, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.Error(t, err)
}

func TestValidate_RequiresJWTSecretWhenStrict(t *testing.T) {
	cfg := &config.Config{}
	require.Error(t, cfg.ValidateStrict())
}

func TestValidateStrict_RejectsInvalidAssetsConfig(t *testing.T) {
	valid := validStrictConfig()
	tests := []struct {
		name   string
		mutate func(*config.Config)
	}{
		{"empty cron", func(c *config.Config) { c.Assets.SyncCron = "" }},
		{"invalid cron", func(c *config.Config) { c.Assets.SyncCron = "not-a-cron" }},
		{"negative delay", func(c *config.Config) { c.Assets.SyncStartupDelay = -time.Second }},
		{"zero retention", func(c *config.Config) { c.Assets.SyncRunRetentionDays = 0 }},
		{"zero AWS timeout", func(c *config.Config) { c.Assets.AWSRequestTimeout = 0 }},
		{"negative AWS timeout", func(c *config.Config) { c.Assets.AWSRequestTimeout = -time.Second }},
		{"zero request timeout", func(c *config.Config) { c.Assets.RequestTimeout = 0 }},
		{"negative request timeout", func(c *config.Config) { c.Assets.RequestTimeout = -time.Second }},
		{"zero sync timeout", func(c *config.Config) { c.Assets.SyncTimeout = 0 }},
		{"negative sync timeout", func(c *config.Config) { c.Assets.SyncTimeout = -time.Second }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := valid
			test.mutate(&cfg)
			require.Error(t, cfg.ValidateStrict())
		})
	}
	require.NoError(t, valid.ValidateStrict())
}

func validStrictConfig() config.Config {
	return config.Config{
		Database: config.DatabaseConfig{DSN: "postgres://test"},
		JWT:      config.JWTConfig{Secret: "12345678901234567890123456789012"},
		Assets:   config.AssetsConfig{SyncCron: "*/15 * * * *", SyncRunRetentionDays: 90, AWSRequestTimeout: 30 * time.Second, RequestTimeout: 30 * time.Second, SyncTimeout: 15 * time.Minute},
	}
}

func TestValidateForMigrate_RequiresDSN(t *testing.T) {
	cfg := &config.Config{}
	require.Error(t, cfg.ValidateForMigrate())
}

func TestValidateForMigrate_AcceptsDSNOnly(t *testing.T) {
	cfg := &config.Config{}
	cfg.Database.DSN = "host=localhost port=5432 user=u password=p dbname=d sslmode=disable"
	// Deliberately no JWT secret — migrations don't need it.
	require.NoError(t, cfg.ValidateForMigrate())
}

func TestLoad_VaultDefaultsFromYAML(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.Equal(t, "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", cfg.Vault.MasterKey)
	require.Equal(t, "", cfg.Vault.MasterKeyFile)
}

func TestLoad_VaultMasterKeyFromEnv(t *testing.T) {
	t.Setenv("OPTIMUS_VAULT_MASTER_KEY", "from-env")
	t.Setenv("OPTIMUS_VAULT_MASTER_KEY_FILE", "/etc/optimus/vault.key")
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.Equal(t, "from-env", cfg.Vault.MasterKey)
	require.Equal(t, "/etc/optimus/vault.key", cfg.Vault.MasterKeyFile)
}

func TestLoad_RejectsMalformedAndOverflowingAssetTimeouts(t *testing.T) {
	for _, key := range []string{"OPTIMUS_ASSETS_REQUEST_TIMEOUT", "OPTIMUS_ASSETS_SYNC_TIMEOUT", "OPTIMUS_ASSETS_AWS_REQUEST_TIMEOUT"} {
		for _, value := range []string{"invalid", "9223372036854775808ns"} {
			t.Run(key+"/"+value, func(t *testing.T) {
				t.Setenv(key, value)
				_, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
				require.Error(t, err)
			})
		}
	}
}

func TestConfigRetentionVsTimeout(t *testing.T) {
	cases := []struct {
		timeout time.Duration
		ok      bool
	}{
		{12 * time.Hour, false}, // equality is not "greater"
		{11*time.Hour + 59*time.Minute, true},
		{13 * time.Hour, false},
	}
	for _, tc := range cases {
		cfg := validStrictConfig()
		cfg.Assets.SyncRunRetentionDays = 1
		cfg.Assets.SyncTimeout = tc.timeout
		err := cfg.ValidateStrict()
		if tc.ok {
			require.NoError(t, err, tc.timeout)
			continue
		}
		require.EqualError(t, err, "assets.sync_run_retention_days must exceed twice assets.sync_timeout", tc.timeout)
	}
}

func TestLoad_AssetsChangeDefaults(t *testing.T) {
	// Shell overrides must not change the defaults under test.
	for _, k := range []string{"OPTIMUS_ASSETS_CHANGE_RETENTION_DAYS", "OPTIMUS_ASSETS_CHANGE_RECORDS_ENABLED"} {
		t.Setenv(k, "") // restores the caller's value at cleanup
		require.NoError(t, os.Unsetenv(k))
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  port: 8080\n"), 0o600))

	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Equal(t, 180, cfg.Assets.ChangeRetentionDays)
	require.True(t, cfg.Assets.ChangeRecordsEnabled)

	cfg, err = config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.Equal(t, 180, cfg.Assets.ChangeRetentionDays)
	require.True(t, cfg.Assets.ChangeRecordsEnabled)
}

func TestLoad_AssetsChangeEnvOverride(t *testing.T) {
	t.Setenv("OPTIMUS_ASSETS_CHANGE_RECORDS_ENABLED", "false")
	t.Setenv("OPTIMUS_ASSETS_CHANGE_RETENTION_DAYS", "30")
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "config.yaml"))
	require.NoError(t, err)
	require.False(t, cfg.Assets.ChangeRecordsEnabled)
	require.Equal(t, 30, cfg.Assets.ChangeRetentionDays)
}

func TestValidateStrict_ChangeRetentionBounds(t *testing.T) {
	for _, days := range []int{-1, 36501} {
		cfg := validStrictConfig()
		cfg.Assets.ChangeRetentionDays = days
		require.EqualError(t, cfg.ValidateStrict(), "assets.change_retention_days must be between 0 and 36500", days)
	}
	for _, days := range []int{0, 36500} {
		cfg := validStrictConfig()
		cfg.Assets.ChangeRetentionDays = days
		require.NoError(t, cfg.ValidateStrict(), days)
	}
}
