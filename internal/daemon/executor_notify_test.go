//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/DropGuard/pyrunner/internal/config"
	"github.com/DropGuard/pyrunner/internal/daemon"
	"github.com/DropGuard/pyrunner/internal/db"
)

// installUvShim puts a fake `uv` on PATH that ignores its arguments and exits
// with the given code, so the executor's `uv run <script>` needs neither a
// uv install nor a python interpreter (same trick as integration_run_test.go).
func installUvShim(t *testing.T, tmpDir, script string) {
	t.Helper()
	fakeBin := filepath.Join(tmpDir, "fakebin")
	require.NoError(t, os.MkdirAll(fakeBin, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fakeBin, "uv"), []byte(script), 0o755))
	oldPath := os.Getenv("PATH")
	require.NoError(t, os.Setenv("PATH", fakeBin+string(os.PathListSeparator)+oldPath))
	t.Cleanup(func() { os.Setenv("PATH", oldPath) })
}

// runShimJob adds a job pointing at a dummy script, runs it manually, and
// returns the recording notifier to assert on.
func runShimJob(t *testing.T, tmpDir, name string) *recordingNotifier {
	t.Helper()
	cfg := config.ForTest(tmpDir)
	require.NoError(t, cfg.EnsureEnv())

	database, err := db.OpenMemory()
	require.NoError(t, err)
	t.Cleanup(func() { database.Close() })
	repo := db.NewRepository(database)

	script := filepath.Join(tmpDir, name+".py")
	require.NoError(t, os.WriteFile(script, []byte("irrelevant\n"), 0o644))

	notifier := &recordingNotifier{}
	executor := daemon.NewExecutor(repo, cfg, notifier)

	require.NoError(t, repo.Add(db.AddJobRequest{
		Name:       name,
		ScriptPath: script,
		Cron:       "0 12 * * *",
	}, time.Now().Add(time.Hour).UnixMilli()))
	job, err := repo.GetByName(name)
	require.NoError(t, err)

	executor.ExecuteJob(job, daemon.TriggerManual)
	return notifier
}

// TestExecuteJobFailureNotifies asserts a failing run (non-zero exit) raises
// a desktop notification carrying the exit code.
func TestExecuteJobFailureNotifies(t *testing.T) {
	tmpDir := t.TempDir()
	installUvShim(t, tmpDir, "#!/bin/sh\nexit 3\n")

	notifier := runShimJob(t, tmpDir, "boom")

	names, reasons := notifier.recorded()
	assert.Equal(t, []string{"boom"}, names, "a non-zero exit must raise a failure notification")
	assert.Equal(t, []string{"exit code 3"}, reasons, "the notification should carry the exit code")
}

// TestExecuteJobSuccessDoesNotNotify asserts a clean run stays quiet — the
// notification path is for failures only.
func TestExecuteJobSuccessDoesNotNotify(t *testing.T) {
	tmpDir := t.TempDir()
	installUvShim(t, tmpDir, "#!/bin/sh\nexit 0\n")

	notifier := runShimJob(t, tmpDir, "fine")

	names, _ := notifier.recorded()
	assert.Empty(t, names, "a successful run must not raise a notification")
}
