package db

type JobStatus string

const (
	JobStatusIdle          JobStatus = "idle"
	JobStatusRunning       JobStatus = "running"
	JobStatusFailed        JobStatus = "failed"
	JobStatusMissingScript JobStatus = "missing_script"
)

type Job struct {
	ID           int64     `db:"id" json:"id"`
	Name         string    `db:"name" json:"name"`
	ScriptPath   string    `db:"script_path" json:"script_path"`
	Cron         string    `db:"cron" json:"cron"`
	NextRunTime  int64     `db:"next_run_time" json:"next_run_time"`
	Status       JobStatus `db:"status" json:"status"`
	LastRunTime  *int64    `db:"last_run_time" json:"last_run_time"`
	LastExitCode *int      `db:"last_exit_code" json:"last_exit_code"`
	PID          *int      `db:"pid" json:"pid"`
	Revision     int64     `db:"revision" json:"revision"`
	ActiveRunID  *int64    `db:"active_run_id" json:"active_run_id,omitempty"`
}

// Run is an execution attempt, retained independently of the task definition.
type Run struct {
	ID          int64  `db:"id" json:"id"`
	JobID       int64  `db:"job_id" json:"job_id"`
	JobName     string `db:"job_name" json:"job_name"`
	Revision    int64  `db:"revision" json:"revision"`
	Trigger     string `db:"trigger_type" json:"trigger"`
	ScheduledAt *int64 `db:"scheduled_at" json:"scheduled_at,omitempty"`
	StartedAt   int64  `db:"started_at" json:"started_at"`
	FinishedAt  *int64 `db:"finished_at" json:"finished_at,omitempty"`
	ExitCode    *int   `db:"exit_code" json:"exit_code,omitempty"`
	Status      string `db:"status" json:"status"`
	Reason      string `db:"reason" json:"reason"`
	PID         *int   `db:"pid" json:"pid,omitempty"`
}

type AddJobRequest struct {
	Name       string `json:"name"`
	ScriptPath string `json:"script_path"`
	Cron       string `json:"cron"`
}

type EditJobRequest struct {
	ScriptPath *string `json:"script_path,omitempty"`
	Cron       *string `json:"cron,omitempty"`
}
