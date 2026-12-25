package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTestDB(t *testing.T) *Repository {
	t.Helper()
	db, err := OpenMemory()
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return NewRepository(db)
}

func TestAddAndGetAll(t *testing.T) {
	repo := setupTestDB(t)

	nextRun := time.Now().UnixMilli()
	require.NoError(t, repo.Add(AddJobRequest{Name: "test-job", ScriptPath: "/tmp/test.py", Cron: "0 12 * * *"}, nextRun))

	jobs, err := repo.GetAll()
	require.NoError(t, err)
	require.Len(t, jobs, 1, "should have one job")
	assert.Equal(t, "test-job", jobs[0].Name)
	assert.Equal(t, JobStatusIdle, jobs[0].Status)
}

func TestGetByName(t *testing.T) {
	repo := setupTestDB(t)

	nextRun := time.Now().UnixMilli()
	require.NoError(t, repo.Add(AddJobRequest{Name: "my-job", ScriptPath: "/tmp/my.py", Cron: "*/5 * * * *"}, nextRun))

	job, err := repo.GetByName("my-job")
	require.NoError(t, err)
	assert.Equal(t, "/tmp/my.py", job.ScriptPath)

	_, err = repo.GetByName("nonexistent")
	assert.Error(t, err, "expected error for nonexistent job")
}

func TestRunningEditAndStaleCompletion(t *testing.T) {
	repo := setupTestDB(t)
	now := time.Now()
	require.NoError(t, repo.Add(AddJobRequest{Name: "daily", ScriptPath: "a.py", Cron: "0 12 * * *"}, now.UnixMilli()))
	job, err := repo.GetByName("daily")
	require.NoError(t, err)
	tomorrow := now.AddDate(0, 0, 1).UnixMilli()
	claimed, run, err := repo.BeginRun(job, "Scheduled", now, &tomorrow)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, tomorrow, claimed.NextRunTime)
	require.Equal(t, now.UnixMilli(), *run.ScheduledAt)
	require.NoError(t, repo.SetRunPID(run.ID, 12345))
	deleted, err := repo.Delete(job.Name)
	require.ErrorIs(t, err, ErrJobRunning)
	require.False(t, deleted)
	cron, next := "*/5 * * * *", now.Add(5*time.Minute).UnixMilli()
	require.NoError(t, repo.Update(job.Name, EditJobRequest{Cron: &cron}, &next))
	require.NoError(t, repo.FinishRun(run.ID, 0, JobStatusIdle, "completed", now))
	updated, err := repo.GetByName(job.Name)
	require.NoError(t, err)
	require.Equal(t, next, updated.NextRunTime)
	require.Nil(t, updated.PID)
	require.Equal(t, 0, *updated.LastExitCode)
	stale, _, err := repo.BeginRun(job, "Scheduled", now.Add(time.Hour), &tomorrow)
	require.NoError(t, err)
	require.Nil(t, stale)
	_, second, err := repo.BeginRun(updated, "Manual", now, nil)
	require.NoError(t, err)
	require.NoError(t, repo.FinishRun(run.ID, 1, JobStatusFailed, "late", now))
	current, err := repo.GetByName(job.Name)
	require.NoError(t, err)
	require.Equal(t, second.ID, *current.ActiveRunID)
	require.Equal(t, JobStatusRunning, current.Status)
	history, err := repo.GetRuns(job.Name, 20)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, "success", history[1].Status)
	require.Equal(t, 12345, *history[1].PID)
}

func TestManualOverlapConsumesOneSlot(t *testing.T) {
	repo := setupTestDB(t)
	now := time.Now()
	require.NoError(t, repo.Add(AddJobRequest{Name: "test", ScriptPath: "a.py", Cron: "* * * * *"}, now.UnixMilli()))
	job, err := repo.GetByName("test")
	require.NoError(t, err)
	claimed, manual, err := repo.BeginRun(job, "Manual", now, nil)
	require.NoError(t, err)
	require.Equal(t, job.NextRunTime, claimed.NextRunTime)
	require.Nil(t, manual.ScheduledAt)
	next := now.Add(time.Minute).UnixMilli()
	duplicate, skip, err := repo.BeginRun(job, "Scheduled", now, &next)
	require.NoError(t, err)
	require.Nil(t, duplicate)
	require.Equal(t, "already_running", skip.Reason)
	require.NoError(t, repo.FinishRun(manual.ID, 0, JobStatusIdle, "completed", now))
	duplicate, _, err = repo.BeginRun(job, "CatchUp", now, &next)
	require.NoError(t, err)
	require.Nil(t, duplicate)
	updated, err := repo.GetByName(job.Name)
	require.NoError(t, err)
	require.Equal(t, next, updated.NextRunTime)
}

func TestMarkAsRunning(t *testing.T) {
	repo := setupTestDB(t)

	now := time.Now().UnixMilli()
	require.NoError(t, repo.Add(AddJobRequest{Name: "job1", ScriptPath: "/tmp/j.py", Cron: "* * * * *"}, now))

	jobs, err := repo.GetAll()
	require.NoError(t, err)
	require.NotEmpty(t, jobs)
	job := jobs[0]

	updated, err := repo.MarkAsRunning(job.ID)
	require.NoError(t, err)
	require.NotNil(t, updated, "expected job to be marked as running")
	assert.Equal(t, JobStatusRunning, updated.Status)
	assert.NotNil(t, updated.LastRunTime, "last_run_time should be set")

	// Second attempt should return nil (already running)
	again, err := repo.MarkAsRunning(job.ID)
	require.NoError(t, err)
	assert.Nil(t, again, "expected nil for already-running job")
}

func TestFinalize(t *testing.T) {
	repo := setupTestDB(t)

	now := time.Now().UnixMilli()
	require.NoError(t, repo.Add(AddJobRequest{Name: "fin", ScriptPath: "/tmp/f.py", Cron: "* * * * *"}, now))

	jobs, err := repo.GetAll()
	require.NoError(t, err)
	require.NotEmpty(t, jobs)
	job := jobs[0]
	_, err = repo.MarkAsRunning(job.ID)
	require.NoError(t, err)

	nextRun := now + 60000
	require.NoError(t, repo.Finalize(job.ID, 0, nextRun, JobStatusIdle))

	updated, err := repo.GetByName("fin")
	require.NoError(t, err)
	assert.Equal(t, JobStatusIdle, updated.Status)
	assert.NotNil(t, updated.LastExitCode)
	assert.Equal(t, 0, *updated.LastExitCode)
	assert.Nil(t, updated.PID, "pid should be nil after finalize")
	assert.Equal(t, nextRun, updated.NextRunTime, "next_run_time should be set by finalize")
}

// TestFinalizeUsesMaxNextRun verifies Finalize cannot roll next_run_time
// backwards. Scenario: a manual run captured the job's existing
// next_run_time, but while it was in flight the scheduler's duplicate-skip
// advanced the slot to a later time. When the manual run finishes it passes
// the earlier captured value; the MAX() keeps the newer value.
func TestFinalizeUsesMaxNextRun(t *testing.T) {
	repo := setupTestDB(t)

	now := time.Now().UnixMilli()
	require.NoError(t, repo.Add(AddJobRequest{Name: "maxrun", ScriptPath: "/tmp/m.py", Cron: "* * * * *"}, now))

	jobs, err := repo.GetAll()
	require.NoError(t, err)
	require.NotEmpty(t, jobs)
	job := jobs[0]
	_, err = repo.MarkAsRunning(job.ID)
	require.NoError(t, err)

	advanceTo := now + 60000
	require.NoError(t, repo.AdvanceNextRun(job.ID, advanceTo))

	// Manual run finishes with the stale pre-advance next_run_time; it must
	// not clobber the already-advanced value.
	require.NoError(t, repo.Finalize(job.ID, 0, now, JobStatusIdle))

	updated, err := repo.GetByName("maxrun")
	require.NoError(t, err)
	assert.Equal(t, advanceTo, updated.NextRunTime, "finalize must not roll back an advanced next_run_time")
}

func TestAdvanceNextRun(t *testing.T) {
	repo := setupTestDB(t)

	now := time.Now().UnixMilli()
	require.NoError(t, repo.Add(AddJobRequest{Name: "adv", ScriptPath: "/tmp/a.py", Cron: "* * * * *"}, now))

	jobs, err := repo.GetAll()
	require.NoError(t, err)
	require.NotEmpty(t, jobs)
	job := jobs[0]

	// Idle job: AdvanceNextRun must not touch it (no running exec owns it).
	next := now + 60000
	require.NoError(t, repo.AdvanceNextRun(job.ID, next))
	unchanged, err := repo.GetByName("adv")
	require.NoError(t, err)
	assert.Equal(t, now, unchanged.NextRunTime, "idle job's next_run_time should be untouched")

	// Running job: advance applies and status is preserved.
	_, err = repo.MarkAsRunning(job.ID)
	require.NoError(t, err)
	require.NoError(t, repo.AdvanceNextRun(job.ID, next))
	advanced, err := repo.GetByName("adv")
	require.NoError(t, err)
	assert.Equal(t, next, advanced.NextRunTime, "running job's next_run_time should advance")
	assert.Equal(t, JobStatusRunning, advanced.Status, "status must be preserved by AdvanceNextRun")
}

func TestDelete(t *testing.T) {
	repo := setupTestDB(t)

	require.NoError(t, repo.Add(AddJobRequest{Name: "del", ScriptPath: "/tmp/d.py", Cron: "* * * * *"}, 0))

	deleted, err := repo.Delete("del")
	require.NoError(t, err)
	assert.True(t, deleted)

	deleted, err = repo.Delete("nonexistent")
	require.NoError(t, err)
	assert.False(t, deleted, "expected false for nonexistent")
}

func TestUpdate(t *testing.T) {
	repo := setupTestDB(t)

	require.NoError(t, repo.Add(AddJobRequest{Name: "upd", ScriptPath: "/tmp/old.py", Cron: "0 * * * *"}, 0))

	newPath := "/tmp/new.py"
	require.NoError(t, repo.Update("upd", EditJobRequest{ScriptPath: &newPath}, nil))

	job, err := repo.GetByName("upd")
	require.NoError(t, err)
	assert.Equal(t, "/tmp/new.py", job.ScriptPath)
}

func TestUpdatePID(t *testing.T) {
	repo := setupTestDB(t)

	require.NoError(t, repo.Add(AddJobRequest{Name: "pid", ScriptPath: "/tmp/p.py", Cron: "* * * * *"}, 0))
	jobs, err := repo.GetAll()
	require.NoError(t, err)
	require.NotEmpty(t, jobs)

	require.NoError(t, repo.UpdatePID(jobs[0].ID, 12345))

	job, err := repo.GetByName("pid")
	require.NoError(t, err)
	require.NotNil(t, job.PID)
	assert.Equal(t, 12345, *job.PID)
}

func TestCleanupStaleJobs(t *testing.T) {
	repo := setupTestDB(t)

	require.NoError(t, repo.Add(AddJobRequest{Name: "stale", ScriptPath: "/tmp/s.py", Cron: "* * * * *"}, 0))
	jobs, err := repo.GetAll()
	require.NoError(t, err)
	require.NotEmpty(t, jobs)
	_, run, err := repo.BeginRun(&jobs[0], "Manual", time.Now(), nil)
	require.NoError(t, err)
	require.NoError(t, repo.SetRunPID(run.ID, 999))

	require.NoError(t, repo.CleanupStaleJobs())

	job, err := repo.GetByName("stale")
	require.NoError(t, err)
	assert.Equal(t, JobStatusIdle, job.Status)
	assert.Nil(t, job.PID, "pid should be nil after cleanup")
	history, err := repo.GetRuns(job.Name, 1)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.Equal(t, "interrupted", history[0].Status)
	require.NotNil(t, history[0].FinishedAt)
}
