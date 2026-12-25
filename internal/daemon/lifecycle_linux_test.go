//go:build linux

package daemon

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/DropGuard/pyrunner/internal/config"
	"github.com/DropGuard/pyrunner/internal/db"
	"github.com/DropGuard/pyrunner/internal/process"
	"github.com/stretchr/testify/require"
)

func TestShutdownDuringSpawn(t *testing.T) {
	cfg := config.ForTest(t.TempDir())
	require.NoError(t, cfg.EnsureEnv())
	database, err := db.Open(cfg.DBPath)
	require.NoError(t, err)
	defer database.Close()
	repo := db.NewRepository(database)
	executor := NewExecutor(repo, cfg, nil)
	script := filepath.Join(cfg.PyrunnerDir, "job.py")
	require.NoError(t, os.WriteFile(script, nil, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(cfg.BinDir, "uv"), []byte("#!/bin/sh\nexec sleep 30\n"), 0700))
	t.Setenv("PATH", cfg.BinDir+":"+os.Getenv("PATH"))
	require.NoError(t, repo.Add(db.AddJobRequest{Name: "slow", ScriptPath: script, Cron: "0 12 * * *"}, time.Now().Add(time.Hour).UnixMilli()))
	job, err := repo.GetByName("slow")
	require.NoError(t, err)
	spawned := make(chan int, 1)
	resume := make(chan struct{})
	executor.spawn = func(path string) (*process.Job, error) {
		child, err := process.Spawn(path)
		if err == nil {
			spawned <- child.PID
			<-resume
		}
		return child, err
	}
	go executor.ExecuteJob(job, TriggerManual)
	var pid int
	select {
	case pid = <-spawned:
	case <-time.After(3 * time.Second):
		t.Fatal("spawn timed out")
	}
	executor.StopAccepting()
	close(resume)
	done := make(chan error, 1)
	go func() { done <- executor.Shutdown() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(4 * time.Second):
		process.KillTree(pid, true)
		t.Fatal("shutdown lost the unregistered child")
	}
	require.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH)
	_, err = executor.begin(job, TriggerManual)
	require.ErrorIs(t, err, errShutdown)
	runs, err := repo.GetRuns(job.Name, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, "daemon_shutdown", runs[0].Reason)
}
