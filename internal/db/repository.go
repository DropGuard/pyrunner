package db

import (
	"database/sql"
	"errors"
	"time"

	"github.com/jmoiron/sqlx"
)

const jobColumns = "id, name, script_path, cron, next_run_time, status, last_run_time, last_exit_code, pid, revision, active_run_id"

var ErrJobRunning = errors.New("task is running; stop it before removing it")

type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) GetAll() ([]Job, error) {
	var jobs []Job
	err := r.db.Select(&jobs, "SELECT "+jobColumns+" FROM jobs")
	return jobs, err
}

func (r *Repository) GetByName(name string) (*Job, error) {
	var job Job
	err := r.db.Get(&job, "SELECT "+jobColumns+" FROM jobs WHERE name = ?", name)
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (r *Repository) Add(job AddJobRequest, nextRunTime int64) error {
	_, err := r.db.Exec(
		"INSERT INTO jobs (name, script_path, cron, next_run_time, status) VALUES (?, ?, ?, ?, ?)",
		job.Name, job.ScriptPath, job.Cron, nextRunTime, JobStatusIdle,
	)
	return err
}

func (r *Repository) Update(name string, data EditJobRequest, nextRunTime *int64) error {
	// Build dynamic UPDATE
	query := "UPDATE jobs SET"
	args := []interface{}{}
	sets := []string{}

	if data.ScriptPath != nil {
		sets = append(sets, " script_path = ?")
		args = append(args, *data.ScriptPath)
	}
	if data.Cron != nil {
		sets = append(sets, " cron = ?")
		args = append(args, *data.Cron)
	}
	if nextRunTime != nil {
		sets = append(sets, " next_run_time = ?")
		args = append(args, *nextRunTime)
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, " revision = revision + 1")

	for i, s := range sets {
		if i == 0 {
			query += s
		} else {
			query += "," + s
		}
	}
	query += " WHERE name = ?"
	args = append(args, name)

	_, err := r.db.Exec(query, args...)
	return err
}

func (r *Repository) Delete(name string) (bool, error) {
	result, err := r.db.Exec("DELETE FROM jobs WHERE name = ? AND status != ?", name, JobStatusRunning)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows == 0 {
		_, lookupErr := r.GetByName(name)
		if lookupErr == nil {
			return false, ErrJobRunning
		}
		if !errors.Is(lookupErr, sql.ErrNoRows) {
			return false, lookupErr
		}
	}
	return rows > 0, nil
}

func (r *Repository) CleanupStaleJobs() error {
	tx, err := r.db.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE runs SET status = 'interrupted', reason = 'daemon_restarted', finished_at = ? WHERE status = 'running'", time.Now().UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE jobs SET status = ?, pid = NULL, active_run_id = NULL, last_exit_code = NULL WHERE status = ?", JobStatusIdle, JobStatusRunning); err != nil {
		return err
	}
	return tx.Commit()
}
