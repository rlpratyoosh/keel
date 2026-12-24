package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/keel-cli/keel/internal/model"
)

type Config struct {
	ProjectDir        string
	Level             int
	LevelExplicit     bool
	SpecIters         int
	SpecItersExplicit bool
	MaxRetries        int
	StepTimeout       time.Duration
	Resume            bool
	AgyBin            string
	EffortAudit       string
	EffortBuild       string
	ModelAudit        string
	ModelBuild        string
	AgyNoServer       bool
	AgySandbox        bool
	AllowDirtySpec    bool
	PromptsDir        string
	Now               string
}

type fileConfig struct {
	Level          *int    `json:"level"`
	SpecIters      *int    `json:"spec_iters"`
	MaxRetries     *int    `json:"max_retries"`
	StepTimeout    *string `json:"step_timeout"`
	AgyBin         *string `json:"agy_bin"`
	EffortAudit    *string `json:"effort_audit"`
	EffortBuild    *string `json:"effort_build"`
	ModelAudit     *string `json:"model_audit"`
	ModelBuild     *string `json:"model_build"`
	AgyNoServer    *bool   `json:"agy_no_server"`
	AgySandbox     *bool   `json:"agy_sandbox"`
	AllowDirtySpec *bool   `json:"allow_dirty_spec"`
	PromptsDir     *string `json:"prompts_dir"`
	Now            *string `json:"now"`
}

var validEfforts = map[string]bool{
	"none":   true,
	"low":    true,
	"medium": true,
	"high":   true,
	"xhigh":  true,
	"max":    true,
}

func defaultConfig() Config {
	return Config{
		Level:       0,
		SpecIters:   3,
		MaxRetries:  2,
		StepTimeout: 15 * time.Minute,
		AgyBin:      "agy",
		EffortAudit: "high",
		EffortBuild: "medium",
		AgyNoServer: true,
		AgySandbox:  true,
	}
}

func LoadConfig(args []string, getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	cliCfg := defaultConfig()
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	fs.IntVar(&cliCfg.Level, "level", cliCfg.Level, "")
	fs.IntVar(&cliCfg.SpecIters, "spec-iters", cliCfg.SpecIters, "")
	fs.IntVar(&cliCfg.MaxRetries, "max-retries", cliCfg.MaxRetries, "")
	fs.DurationVar(&cliCfg.StepTimeout, "step-timeout", cliCfg.StepTimeout, "")
	fs.BoolVar(&cliCfg.Resume, "resume", cliCfg.Resume, "")
	fs.StringVar(&cliCfg.AgyBin, "agy-bin", cliCfg.AgyBin, "")
	fs.StringVar(&cliCfg.EffortAudit, "effort-audit", cliCfg.EffortAudit, "")
	fs.StringVar(&cliCfg.EffortBuild, "effort-build", cliCfg.EffortBuild, "")
	fs.StringVar(&cliCfg.ModelAudit, "model-audit", cliCfg.ModelAudit, "")
	fs.StringVar(&cliCfg.ModelBuild, "model-build", cliCfg.ModelBuild, "")
	fs.BoolVar(&cliCfg.AgyNoServer, "agy-no-server", cliCfg.AgyNoServer, "")
	fs.BoolVar(&cliCfg.AgySandbox, "agy-sandbox", cliCfg.AgySandbox, "")
	fs.BoolVar(&cliCfg.AllowDirtySpec, "allow-dirty-spec", cliCfg.AllowDirtySpec, "")
	fs.StringVar(&cliCfg.PromptsDir, "prompts-dir", cliCfg.PromptsDir, "")
	fs.StringVar(&cliCfg.Now, "now", cliCfg.Now, "")

	if err := fs.Parse(args); err != nil {
		return Config{}, model.NewExitError(2, "invalid CLI flags", err)
	}
	if fs.NArg() != 1 {
		return Config{}, model.NewExitError(2, "expected exactly one <project-dir> argument", nil)
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	cfg := defaultConfig()
	cfg.ProjectDir = fs.Arg(0)

	if err := applyFileConfig(&cfg, filepath.Join(cfg.ProjectDir, ".keel.json")); err != nil {
		return Config{}, err
	}
	if err := applyEnvConfig(&cfg, getenv); err != nil {
		return Config{}, err
	}
	applyCLIFlags(&cfg, cliCfg, visited)

	if err := validateConfig(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyFileConfig(cfg *Config, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil
		}
		return model.NewExitError(2, fmt.Sprintf("failed to read %s", path), err)
	}

	var fc fileConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&fc); err != nil {
		return model.NewExitError(2, fmt.Sprintf("invalid %s", path), err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return model.NewExitError(2, fmt.Sprintf("invalid trailing content in %s", path), nil)
	}

	if fc.Level != nil {
		cfg.Level = *fc.Level
	}
	if fc.SpecIters != nil {
		cfg.SpecIters = *fc.SpecIters
	}
	if fc.MaxRetries != nil {
		cfg.MaxRetries = *fc.MaxRetries
	}
	if fc.StepTimeout != nil {
		d, err := time.ParseDuration(*fc.StepTimeout)
		if err != nil {
			return model.NewExitError(2, "invalid step_timeout in .keel.json", err)
		}
		cfg.StepTimeout = d
	}
	if fc.AgyBin != nil {
		cfg.AgyBin = *fc.AgyBin
	}
	if fc.EffortAudit != nil {
		cfg.EffortAudit = *fc.EffortAudit
	}
	if fc.EffortBuild != nil {
		cfg.EffortBuild = *fc.EffortBuild
	}
	if fc.ModelAudit != nil {
		cfg.ModelAudit = *fc.ModelAudit
	}
	if fc.ModelBuild != nil {
		cfg.ModelBuild = *fc.ModelBuild
	}
	if fc.AgyNoServer != nil {
		cfg.AgyNoServer = *fc.AgyNoServer
	}
	if fc.AgySandbox != nil {
		cfg.AgySandbox = *fc.AgySandbox
	}
	if fc.AllowDirtySpec != nil {
		cfg.AllowDirtySpec = *fc.AllowDirtySpec
	}
	if fc.PromptsDir != nil {
		cfg.PromptsDir = *fc.PromptsDir
	}
	if fc.Now != nil {
		cfg.Now = *fc.Now
	}
	return nil
}

func applyEnvConfig(cfg *Config, getenv func(string) string) error {
	if raw := getenv("KEEL_LEVEL"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return model.NewExitError(2, "invalid KEEL_LEVEL", err)
		}
		cfg.Level = v
		cfg.LevelExplicit = true
	}
	if raw := getenv("KEEL_SPEC_ITERS"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return model.NewExitError(2, "invalid KEEL_SPEC_ITERS", err)
		}
		cfg.SpecIters = v
		cfg.SpecItersExplicit = true
	}
	if raw := getenv("KEEL_MAX_RETRIES"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return model.NewExitError(2, "invalid KEEL_MAX_RETRIES", err)
		}
		cfg.MaxRetries = v
	}
	if raw := getenv("KEEL_STEP_TIMEOUT"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return model.NewExitError(2, "invalid KEEL_STEP_TIMEOUT", err)
		}
		cfg.StepTimeout = d
	}
	if raw := getenv("KEEL_RESUME"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return model.NewExitError(2, "invalid KEEL_RESUME", err)
		}
		cfg.Resume = v
	}
	if raw := getenv("KEEL_AGY_BIN"); raw != "" {
		cfg.AgyBin = raw
	}
	if raw := getenv("KEEL_EFFORT_AUDIT"); raw != "" {
		cfg.EffortAudit = raw
	}
	if raw := getenv("KEEL_EFFORT_BUILD"); raw != "" {
		cfg.EffortBuild = raw
	}
	if raw := getenv("KEEL_MODEL_AUDIT"); raw != "" {
		cfg.ModelAudit = raw
	}
	if raw := getenv("KEEL_MODEL_BUILD"); raw != "" {
		cfg.ModelBuild = raw
	}
	if raw := getenv("KEEL_AGY_NO_SERVER"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return model.NewExitError(2, "invalid KEEL_AGY_NO_SERVER", err)
		}
		cfg.AgyNoServer = v
	}
	if raw := getenv("KEEL_AGY_SANDBOX"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return model.NewExitError(2, "invalid KEEL_AGY_SANDBOX", err)
		}
		cfg.AgySandbox = v
	}
	if raw := getenv("KEEL_ALLOW_DIRTY_SPEC"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return model.NewExitError(2, "invalid KEEL_ALLOW_DIRTY_SPEC", err)
		}
		cfg.AllowDirtySpec = v
	}
	if raw := getenv("KEEL_PROMPTS_DIR"); raw != "" {
		cfg.PromptsDir = raw
	}
	if raw := getenv("KEEL_NOW"); raw != "" {
		cfg.Now = raw
	}
	return nil
}

func applyCLIFlags(cfg *Config, cliCfg Config, visited map[string]bool) {
	if visited["level"] {
		cfg.Level = cliCfg.Level
		cfg.LevelExplicit = true
	}
	if visited["spec-iters"] {
		cfg.SpecIters = cliCfg.SpecIters
		cfg.SpecItersExplicit = true
	}
	if visited["max-retries"] {
		cfg.MaxRetries = cliCfg.MaxRetries
	}
	if visited["step-timeout"] {
		cfg.StepTimeout = cliCfg.StepTimeout
	}
	if visited["resume"] {
		cfg.Resume = cliCfg.Resume
	}
	if visited["agy-bin"] {
		cfg.AgyBin = cliCfg.AgyBin
	}
	if visited["effort-audit"] {
		cfg.EffortAudit = cliCfg.EffortAudit
	}
	if visited["effort-build"] {
		cfg.EffortBuild = cliCfg.EffortBuild
	}
	if visited["model-audit"] {
		cfg.ModelAudit = cliCfg.ModelAudit
	}
	if visited["model-build"] {
		cfg.ModelBuild = cliCfg.ModelBuild
	}
	if visited["agy-no-server"] {
		cfg.AgyNoServer = cliCfg.AgyNoServer
	}
	if visited["agy-sandbox"] {
		cfg.AgySandbox = cliCfg.AgySandbox
	}
	if visited["allow-dirty-spec"] {
		cfg.AllowDirtySpec = cliCfg.AllowDirtySpec
	}
	if visited["prompts-dir"] {
		cfg.PromptsDir = cliCfg.PromptsDir
	}
	if visited["now"] {
		cfg.Now = cliCfg.Now
	}
}

func validateConfig(cfg Config) error {
	if cfg.ProjectDir == "" {
		return model.NewExitError(2, "project directory must not be empty", nil)
	}
	if cfg.Level != 0 && cfg.Level != 1 {
		return model.NewExitError(2, fmt.Sprintf("invalid level %d: must be 0 or 1", cfg.Level), nil)
	}
	if cfg.SpecIters < 1 || cfg.SpecIters > 5 {
		return model.NewExitError(2, fmt.Sprintf("invalid spec_iters %d: must be between 1 and 5", cfg.SpecIters), nil)
	}
	if cfg.MaxRetries < 0 || cfg.MaxRetries > 5 {
		return model.NewExitError(2, fmt.Sprintf("invalid max_retries %d: must be between 0 and 5", cfg.MaxRetries), nil)
	}
	if cfg.StepTimeout <= 0 {
		return model.NewExitError(2, fmt.Sprintf("invalid step_timeout %s: must be > 0s", cfg.StepTimeout), nil)
	}
	if cfg.AgyBin == "" {
		return model.NewExitError(2, "agy_bin must not be empty", nil)
	}
	if !validEfforts[cfg.EffortAudit] {
		return model.NewExitError(2, fmt.Sprintf("invalid effort_audit %q", cfg.EffortAudit), nil)
	}
	if !validEfforts[cfg.EffortBuild] {
		return model.NewExitError(2, fmt.Sprintf("invalid effort_build %q", cfg.EffortBuild), nil)
	}
	if cfg.Now != "" {
		t, err := time.Parse(time.RFC3339, cfg.Now)
		if err != nil {
			return model.NewExitError(2, fmt.Sprintf("invalid now timestamp %q: must be RFC3339 UTC", cfg.Now), err)
		}
		if _, offset := t.Zone(); offset != 0 {
			return model.NewExitError(2, fmt.Sprintf("invalid now timestamp %q: must be UTC", cfg.Now), nil)
		}
	}
	return nil
}
