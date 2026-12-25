package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/DropGuard/pyrunner/internal/config"
	"github.com/DropGuard/pyrunner/internal/daemon"
	"github.com/DropGuard/pyrunner/internal/db"
	"github.com/DropGuard/pyrunner/internal/logging"
	"github.com/DropGuard/pyrunner/internal/notify"
	"github.com/DropGuard/pyrunner/internal/process"
	"github.com/DropGuard/pyrunner/internal/singleton"
)

// processKiller abstracts process-tree termination so tests can assert the
// startup/shutdown cleanup ordering without spawning real processes.
type processKiller interface {
	KillTree(pid int, force bool) error
}

type realProcessKiller struct{}

func (realProcessKiller) KillTree(pid int, force bool) error {
	return process.KillTree(pid, force)
}

// Reap tracked process groups from interrupted runs before clearing their PIDs.
func killRunningJobs(repo *db.Repository, killer processKiller) error {
	jobs, err := repo.GetAll()
	if err != nil {
		log.Printf("Failed to list running jobs for cleanup: %v\n", err)
		return err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []error
	for _, job := range jobs {
		if job.Status == db.JobStatusRunning && job.PID != nil {
			wg.Add(1)
			go func(pid int, name string) {
				defer wg.Done()
				if err := killer.KillTree(pid, false); err == nil {
					log.Printf("Killed running job %s (pid %d)\n", name, pid)
				} else {
					mu.Lock()
					failures = append(failures, fmt.Errorf("kill %s (pid %d): %w", name, pid, err))
					mu.Unlock()
				}
			}(*job.PID, job.Name)
		}
	}
	wg.Wait()
	return errors.Join(failures...)
}

// cleanupStaleRunningJobs reaps orphaned process trees left by a crashed
// daemon, then resets their DB rows back to idle. The kill must come first:
// CleanupStaleJobs overwrites pid with NULL, and once the pid is gone the
// still-alive child (uv → python) can never be reached again.
func cleanupStaleRunningJobs(repo *db.Repository, killer processKiller) error {
	if err := killRunningJobs(repo, killer); err != nil {
		return err
	}
	return repo.CleanupStaleJobs()
}

// jobRunner abstracts the execution of a single job, so tests can inject a
// fake and assert the catch-up selection without spawning real processes.
type jobRunner interface {
	ExecuteJob(job *db.Job, trigger daemon.TriggerType)
}

// catchUpMissedJobs runs every job whose next_run_time is already in the past
// (and not currently running), compensating for missed slots. This is the
// daemon's catch-up behavior. Each compensated job is executed once; its
// next_run_time is then advanced to a future occurrence by ExecuteJob.
//
// It returns the number of jobs it started running, so callers/tests can
// assert the compensation actually happened.
func catchUpMissedJobs(repo *db.Repository, runner jobRunner, now time.Time) int {
	jobs, err := repo.GetAll()
	if err != nil {
		log.Printf("Failed to load jobs: %v\n", err)
		return 0
	}

	count := 0
	nowMS := now.UnixMilli()
	for _, job := range jobs {
		if job.NextRunTime <= nowMS && job.Status != db.JobStatusRunning {
			job := job // capture
			go runner.ExecuteJob(&job, daemon.TriggerCatchUp)
			count++
		}
	}
	return count
}

func main() {
	os.Exit(run())
}

// run starts the daemon and blocks until it is asked to shut down, returning
// a process exit code.
// Keeping os.Exit in main() (rather than scattering it through run) makes the
// startup/teardown sequence testable and keeps the single exit path explicit.
func run() int {
	cfg := config.New()
	if err := cfg.EnsureEnv(); err != nil {
		log.Printf("Failed to create directories: %v\n", err)
		return 1
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	// --- Singleton guard (atomic, before any side effects) ---
	lock, err := singleton.Acquire(filepath.Join(cfg.PyrunnerDir, "daemon.lock"))
	if err != nil {
		log.Printf("PyRunner daemon is already running: %v\n", err)
		return 1
	}
	defer lock.Release()

	file, err := logging.Open(filepath.Join(cfg.PyrunnerDir, "daemon.log"))
	if err != nil {
		log.Printf("Open daemon log: %v", err)
		return 1
	}
	defer file.Close()
	defer log.SetOutput(log.Writer())
	log.SetOutput(file)

	// Open database
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Printf("Failed to open database: %v\n", err)
		return 1
	}
	defer database.Close()

	// Start HTTP server on the Unix socket (clean stale socket file first).
	os.Remove(cfg.DaemonIpcPath)
	listener, err := net.Listen("unix", cfg.DaemonIpcPath)
	if err != nil {
		log.Printf("Failed to listen on socket: %v\n", err)
		return 1
	}
	defer os.Remove(cfg.DaemonIpcPath)
	defer listener.Close()
	if err := secureSocket(cfg.DaemonIpcPath); err != nil {
		listener.Close()
		log.Printf("Failed to secure socket: %v\n", err)
		return 1
	}

	repo := db.NewRepository(database)

	// Reap orphaned process trees from a previous crash, then reset their DB
	// rows to idle. Kill must precede the reset: once CleanupStaleJobs nulls
	// the pid column, a still-alive child can never be reached again.
	if err := cleanupStaleRunningJobs(repo, realProcessKiller{}); err != nil {
		log.Printf("Failed to clean up interrupted jobs: %v\n", err)
		return 1
	}

	scheduler := daemon.NewCronJobManager()
	executor := daemon.NewExecutor(repo, cfg, notify.Desktop())
	// Load and schedule existing jobs
	jobs, err := repo.GetAll()
	if err != nil {
		log.Printf("Failed to load jobs: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Catch up missed jobs (compensation for time the daemon was down).
	startup := time.Now()
	catchUpMissedJobs(repo, executor, startup)

	for _, job := range jobs {
		job := job // capture
		// Schedule all jobs. A stored cron that fails to parse must not fail
		// silently — the daemon would report the job as scheduled while it
		// never fires.
		first := time.UnixMilli(job.NextRunTime)
		if !first.After(startup) {
			first = time.Time{}
		}
		if err := scheduler.ScheduleAt(job.Name, job.Cron, first, func() {
			executor.ExecuteJob(&job, daemon.TriggerScheduled)
		}); err != nil {
			log.Printf("Failed to schedule job %s (cron %q): %v\n", job.Name, job.Cron, err)
		}
	}

	log.Printf("PyRunner daemon started (pid %d) with %d jobs\n", os.Getpid(), len(jobs))

	// Perform shutdown in one place, including when Serve fails unexpectedly.
	server := daemon.NewServer(repo, scheduler, executor, cfg, stop)
	httpServer := &http.Server{Handler: server.Router()}
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()
	maintenance := time.NewTicker(time.Second)
	defer maintenance.Stop()
	exitCode := 0
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case err := <-served:
			log.Printf("Server stopped: %v", err)
			exitCode = 1
			break loop
		case <-maintenance.C:
			executor.RetryPending()
		}
	}
	log.Print("Shutting down")
	executor.StopAccepting()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP shutdown: %v", err)
		httpServer.Close()
	}
	scheduler.StopAll()
	if err := executor.Shutdown(); err != nil {
		log.Printf("Shutdown: %v", err)
		exitCode = 1
	}
	return exitCode
}
