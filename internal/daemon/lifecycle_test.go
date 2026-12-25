package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DropGuard/pyrunner/internal/config"
	"github.com/DropGuard/pyrunner/internal/db"
	"github.com/stretchr/testify/require"
)

// Abort each transaction after it has updated jobs. SQLite must roll the job
// back together with its history row, and retry only the failed operation.
func TestRecoveryAfterDatabaseWriteFailure(t *testing.T) {
	cfg := config.ForTest(t.TempDir())
	require.NoError(t, cfg.EnsureEnv())
	database, err := db.Open(cfg.DBPath)
	require.NoError(t, err)
	defer database.Close()
	repo := db.NewRepository(database)
	executor := NewExecutor(repo, cfg, nil)
	defer executor.Shutdown()
	due := time.Now().Add(-time.Hour).UnixMilli()
	require.NoError(t, repo.Add(db.AddJobRequest{Name: "daily", ScriptPath: filepath.Join(cfg.PyrunnerDir, "missing.py"), Cron: "0 12 * * *"}, due))
	job, err := repo.GetByName("daily")
	require.NoError(t, err)
	database.MustExec("CREATE TRIGGER reject_claim BEFORE INSERT ON runs BEGIN SELECT RAISE(ABORT,'busy'); END")
	executor.ExecuteJob(job, TriggerScheduled)
	snapshot, err := repo.GetByName(job.Name)
	require.NoError(t, err)
	require.Equal(t, due, snapshot.NextRunTime)
	database.MustExec("DROP TRIGGER reject_claim")
	database.MustExec("CREATE TRIGGER reject_finish BEFORE UPDATE ON runs BEGIN SELECT RAISE(ABORT,'busy'); END")
	executor.RetryPending()
	require.Eventually(t, func() bool {
		executor.mu.Lock()
		defer executor.mu.Unlock()
		return len(executor.pending) == 1
	}, 3*time.Second, 10*time.Millisecond)
	snapshot, err = repo.GetByName(job.Name)
	require.NoError(t, err)
	require.Equal(t, db.JobStatusRunning, snapshot.Status)
	database.MustExec("DROP TRIGGER reject_finish")
	executor.RetryPending()
	snapshot, err = repo.GetByName(job.Name)
	require.NoError(t, err)
	require.Equal(t, db.JobStatusMissingScript, snapshot.Status)
	runs, err := repo.GetRuns(job.Name, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, due, *runs[0].ScheduledAt)
	require.Equal(t, "script not found", runs[0].Reason)
	output, err := os.ReadFile(filepath.Join(cfg.LogsDir, "daily.log"))
	require.NoError(t, err)
	require.Contains(t, string(output), "Delay:")
}
