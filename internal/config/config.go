// Package config resolves Projectdoro's settings.
//
// Precedence is flag > PD_* environment > config.toml > built-in default. The
// environment exists for one-off overrides only: Polybar, an interactive shell
// and systemd user units each see a different environment, so it cannot be a
// configuration mechanism.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/BurntSushi/toml"
)

// Icons are the glyphs rendered in the Polybar label and the TUI header.
type Icons struct {
	Idle     string `toml:"idle"`
	Running  string `toml:"running"`
	Paused   string `toml:"paused"`
	Overtime string `toml:"overtime"`
	Break    string `toml:"break"`
}

// Notify controls desktop notifications.
type Notify struct {
	Enabled bool     `toml:"enabled"`
	Events  []string `toml:"events"`
	Command string   `toml:"command"`
}

// Config is the resolved configuration.
type Config struct {
	Target      int    `toml:"target"`       // minutes, 0 disables the target
	BreakTarget int    `toml:"break_target"` // minutes
	AutoAdvance bool   `toml:"auto_advance"` // advance the cycle at each target
	GridDays    int    `toml:"grid_days"`
	DBPath      string `toml:"db_path"`
	Picker      string `toml:"picker"`
	Notify      Notify `toml:"notify"`
	Icons       Icons  `toml:"icons"`

	File string `toml:"-"` // config file that was read, empty when only defaults
}

// Default returns the built-in configuration.
func Default() Config {
	return Config{
		Target:      25,
		BreakTarget: 5,
		AutoAdvance: true,
		GridDays:    14,
		Picker:      "rofi -dmenu -p project",
		Notify: Notify{
			Enabled: true,
			Events:  []string{"start", "target", "suspend", "recover"},
		},
		Icons: Icons{
			// Nerd Font glyphs: the bar's fonts cover these, unlike emoji,
			// which render as nothing and collapse the module to zero width.
			Idle:     "\uf017", // clock
			Running:  "\uf04b", // play
			Paused:   "\uf04c", // pause
			Overtime: "\uf253", // hourglass-end
			Break:    "\uf0f4", // coffee
		},
	}
}

// Load reads path if it exists, then applies PD_* overrides.
func Load(path string) (Config, error) {
	cfg := Default()
	cfg.File = path

	if path != "" {
		if _, err := os.Stat(path); err == nil {
			md, err := toml.DecodeFile(path, &cfg)
			if err != nil {
				return cfg, fmt.Errorf("config %s: %w", path, err)
			}
			if undecoded := md.Undecoded(); len(undecoded) > 0 {
				return cfg, fmt.Errorf("config %s: unknown key %q", path, undecoded[0].String())
			}
			cfg.File = path
		} else if !os.IsNotExist(err) {
			return cfg, err
		}
	}

	if err := applyEnv(&cfg); err != nil {
		return cfg, err
	}
	normalize(&cfg)
	if err := validate(cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func applyEnv(cfg *Config) error {
	if v := os.Getenv("PD_TARGET"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("PD_TARGET: %w", err)
		}
		cfg.Target = n
	}
	if v := os.Getenv("PD_BREAK_TARGET"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("PD_BREAK_TARGET: %w", err)
		}
		cfg.BreakTarget = n
	}
	if v := os.Getenv("PD_GRID_DAYS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("PD_GRID_DAYS: %w", err)
		}
		cfg.GridDays = n
	}
	if v := os.Getenv("PD_DB"); v != "" {
		cfg.DBPath = v
	}
	return nil
}

func normalize(cfg *Config) {
	def := Default().Icons
	if cfg.Icons.Idle == "" {
		cfg.Icons.Idle = def.Idle
	}
	if cfg.Icons.Running == "" {
		cfg.Icons.Running = def.Running
	}
	if cfg.Icons.Paused == "" {
		cfg.Icons.Paused = def.Paused
	}
	if cfg.Icons.Overtime == "" {
		cfg.Icons.Overtime = def.Overtime
	}
	if cfg.Icons.Break == "" {
		cfg.Icons.Break = def.Break
	}
	if cfg.Picker == "" {
		cfg.Picker = Default().Picker
	}
	if len(cfg.Notify.Events) == 0 && cfg.Notify.Enabled {
		cfg.Notify.Events = Default().Notify.Events
	}
}

func validate(cfg Config) error {
	if cfg.Target < 0 {
		return fmt.Errorf("target must not be negative")
	}
	if cfg.BreakTarget < 0 {
		return fmt.Errorf("break_target must not be negative")
	}
	if cfg.GridDays < 1 || cfg.GridDays > 366 {
		return fmt.Errorf("grid_days must be between 1 and 366")
	}
	return nil
}

// ConfigPath returns $PD_CONFIG, or the XDG location.
func ConfigPath() string {
	if v := os.Getenv("PD_CONFIG"); v != "" {
		return v
	}
	return filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "projectdoro", "config.toml")
}

// DBPath resolves the database location: flag, then PD_DB (already applied to
// cfg.DBPath), then the config file, then XDG data.
func DBPath(cfg Config, flagValue string) string {
	if flagValue != "" {
		return expand(flagValue)
	}
	if cfg.DBPath != "" {
		return expand(cfg.DBPath)
	}
	return filepath.Join(xdgDir("XDG_DATA_HOME", filepath.Join(".local", "share")), "projectdoro", "projectdoro.db")
}

func xdgDir(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fallback
	}
	return filepath.Join(home, fallback)
}

func expand(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if len(p) > 1 && p[0] == '~' && p[1] == '/' {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
