package model

import "time"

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
