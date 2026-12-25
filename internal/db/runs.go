package db

import (
	"database/sql"
	"errors"
	"time"
)

// BeginRun consumes a schedule slot and claims an execution atomically. Old
// callbacks dispatched before a configuration edit cannot run the old script.
func (r *Repository) BeginRun(expected *Job, trigger string, now time.Time, nextRun *int64) (*Job, *Run, error) {
	tx, err := r.db.Beginx()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	var job Job
	if err := tx.Get(&job, "SELECT "+jobColumns+" FROM jobs WHERE id = ?", expected.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if job.Revision != expected.Revision || (nextRun != nil && job.NextRunTime > now.UnixMilli()) {
		return nil, nil, nil
	}
	run := &Run{JobID: job.ID, JobName: job.Name, Revision: job.Revision, Trigger: trigger, StartedAt: now.UnixMilli(), Status: "running"}
	if nextRun != nil {
		scheduled := job.NextRunTime
		run.ScheduledAt = &scheduled
		if _, err := tx.Exec("UPDATE jobs SET next_run_time = ? WHERE id = ?", *nextRun, job.ID); err != nil {
			return nil, nil, err
		}
		job.NextRunTime = *nextRun
	}
	if job.Status == JobStatusRunning {
		run.Status, run.Reason = "skipped", "already_running"
		run.FinishedAt = &run.StartedAt
	}
	result, err := tx.Exec(`INSERT INTO runs (job_id, job_name, revision, trigger_type, scheduled_at, started_at, finished_at, status, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, run.JobID, run.JobName, run.Revision, run.Trigger, run.ScheduledAt, run.StartedAt, run.FinishedAt, run.Status, run.Reason)
	if err != nil {
		return nil, nil, err
	}
	run.ID, err = result.LastInsertId()
	if err != nil {
		return nil, nil, err
	}
	if run.Status == "running" {
		if _, err := tx.Exec("UPDATE jobs SET status = ?, last_run_time = ?, pid = NULL, active_run_id = ? WHERE id = ?", JobStatusRunning, run.StartedAt, run.ID, job.ID); err != nil {
			return nil, nil, err
		}
		job.Status, job.LastRunTime, job.PID, job.ActiveRunID = JobStatusRunning, &run.StartedAt, nil, &run.ID
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	if run.Status == "skipped" {
		return nil, run, nil
	}
	return &job, run, nil
}

func (r *Repository) SetRunPID(runID int64, pid int) error {
	tx, err := r.db.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE jobs SET pid = ? WHERE active_run_id = ?", pid, runID); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE runs SET pid = ? WHERE id = ?", pid, runID); err != nil {
		return err
	}
	return tx.Commit()
}

// FinishRun changes only the result of this execution, never its schedule.
// The run ID prevents late or retried completion from changing a newer run.
func (r *Repository) FinishRun(runID int64, exitCode int, status JobStatus, reason string, finishedAt time.Time) error {
	tx, err := r.db.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE jobs SET status = ?, last_exit_code = ?, pid = NULL, active_run_id = NULL WHERE active_run_id = ?", status, exitCode, runID); err != nil {
		return err
	}
	runStatus := "failed"
	if status == JobStatusIdle {
		runStatus = "success"
	}
	if _, err := tx.Exec("UPDATE runs SET status = ?, exit_code = ?, reason = ?, finished_at = ? WHERE id = ? AND status = 'running'", runStatus, exitCode, reason, finishedAt.UnixMilli(), runID); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) GetRun(name string, id int64) (*Run, error) {
	var run Run
	if err := r.db.Get(&run, "SELECT * FROM runs WHERE job_name = ? AND id = ?", name, id); err != nil {
		return nil, err
	}
	return &run, nil
}

func (r *Repository) GetRuns(name string, limit int) ([]Run, error) {
	runs := []Run{}
	err := r.db.Select(&runs, "SELECT * FROM runs WHERE job_name = ? ORDER BY id DESC LIMIT ?", name, limit)
	return runs, err
}
