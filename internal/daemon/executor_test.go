package daemon_test

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/DropGuard/pyrunner/internal/config"
	"github.com/DropGuard/pyrunner/internal/daemon"
	"github.com/DropGuard/pyrunner/internal/db"
)

// recordingNotifier captures NotifyFailure calls so tests can assert which
// failures raise a desktop notification. The mutex covers concurrent
// callbacks (executor goroutines for different jobs).
type recordingNotifier struct {
	mu      sync.Mutex
	names   []string
	reasons []string
}

func (r *recordingNotifier) NotifyFailure(jobName, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = append(r.names, jobName)
	r.reasons = append(r.reasons, reason)
	return nil
}

func (r *recordingNotifier) recorded() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.names...), append([]string(nil), r.reasons...)
}

// TestExecuteJobMissingScript verifies that a job whose script has vanished
// finalizes into the missing_script status (not the generic failed status),
// so the task list can tell the user to repoint the entrypoint instead of
// just reporting a red failure. It also asserts the failure raises a desktop
// notification naming the reason.
func TestExecuteJobMissingScript(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.ForTest(tmpDir)
	require.NoError(t, cfg.EnsureEnv())

	database, err := db.OpenMemory()
	require.NoError(t, err)
	t.Cleanup(func() { database.Close() })
	repo := db.NewRepository(database)

	notifier := &recordingNotifier{}
	executor := daemon.NewExecutor(repo, cfg, notifier)

	require.NoError(t, repo.Add(db.AddJobRequest{
		Name:       "gone",
		ScriptPath: filepath.Join(tmpDir, "nope.py"),
		Cron:       "0 12 * * *",
	}, time.Now().Add(time.Hour).UnixMilli()))

	job, err := repo.GetByName("gone")
	require.NoError(t, err)

	executor.ExecuteJob(job, daemon.TriggerManual)

	updated, err := repo.GetByName("gone")
	require.NoError(t, err)
	assert.Equal(t, db.JobStatusMissingScript, updated.Status, "a vanished script should surface as missing_script")
	require.NotNil(t, updated.LastExitCode)
	assert.Equal(t, -1, *updated.LastExitCode, "spawn failure records exit code -1")
	assert.Nil(t, updated.PID, "no process was spawned, pid must be cleared")

	names, reasons := notifier.recorded()
	assert.Equal(t, []string{"gone"}, names, "a missing script must raise a failure notification")
	assert.Equal(t, []string{"script not found"}, reasons, "the notification should name the actionable reason")
}
