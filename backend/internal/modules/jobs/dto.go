// Package jobs tracks user-visible background tasks: status, progress, result.
package jobs

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/shared/perm"
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusRetrying  = "retrying"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"

	PermReadAny = "jobs:read:any"

	TaskDemo    = "demo.countdown"
	TaskCleanup = "jobs.cleanup"
)

var Permissions = []perm.Def{
	{Name: PermReadAny, Description: "View background jobs of all users"},
}

type Job struct {
	ID         uuid.UUID       `json:"id"`
	Type       string          `json:"type"`
	OwnerID    *uuid.UUID      `json:"owner_id"`
	Status     string          `json:"status"`
	Progress   int             `json:"progress"`
	Message    string          `json:"message"`
	Payload    json.RawMessage `json:"payload"`
	Result     json.RawMessage `json:"result"`
	Error      string          `json:"error"`
	Attempts   int             `json:"attempts"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
	StartedAt  *time.Time      `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at"`
}

// Terminal reports whether the job will not change any more.
func (j Job) Terminal() bool { return j.Status == StatusSucceeded || j.Status == StatusFailed }

type Filter struct {
	OwnerID *uuid.UUID
	Status  string
	Type    string
}

// DemoRequest starts a demo job that counts steps and optionally fails first.
type DemoRequest struct {
	Steps     int `json:"steps"`
	StepMS    int `json:"step_ms"`
	FailTimes int `json:"fail_times"`
}

func (r *DemoRequest) Validate() map[string]string {
	errs := map[string]string{}
	if r.Steps == 0 {
		r.Steps = 5
	}
	if r.StepMS == 0 {
		r.StepMS = 300
	}
	if r.Steps < 1 || r.Steps > 50 {
		errs["steps"] = "must be between 1 and 50"
	}
	if r.StepMS < 1 || r.StepMS > 2000 {
		errs["step_ms"] = "must be between 1 and 2000"
	}
	if r.FailTimes < 0 || r.FailTimes > 3 {
		errs["fail_times"] = "must be between 0 and 3"
	}
	return errs
}
