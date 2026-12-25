package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/DropGuard/pyrunner/internal/db"
	"github.com/DropGuard/pyrunner/internal/notify"
	"github.com/DropGuard/pyrunner/internal/process"
)

// pipeDrainGrace bounds how long the executor keeps draining a job's output
// pipes after the main process has been reaped. It only elapses when a
// grandchild inherited the pipes and outlived the script; in the normal case
// EOF arrives the instant the child exits. The grace keeps such runs bounded
// while still giving any straggler output a fair chance to land.
const pipeDrainGrace = 2 * time.Second

type Executor struct {
	repo   *db.Repository
	config interface {
		GetLogsDir() string
		GetDefaultTimeout() int
	}
	notifier       notify.Notifier
	notifyWarnOnce sync.Once
	mu             sync.Mutex
	wg             sync.WaitGroup
	stopping       bool
	active         map[int64]*activeExecution
	pending        map[int64]completion
	retryClaims    map[int64]retryClaim
	spawn          func(string) (*process.Job, error)
}

// TriggerType identifies why a job is being executed. It drives two things:
//   - the run-type label written into the job log ("Scheduled"/"CatchUp"/"Manual"), and
//   - whether next_run_time is advanced on admission.
//
// Scheduled (cron fired) and CatchUp (missed slot made up at daemon start)
// both consume the schedule and advance next_run_time. Manual (user ran it)
// does NOT advance next_run_time — the user just wants to run it once without
// disturbing the scheduled cadence.
type TriggerType int

const (
	TriggerScheduled TriggerType = iota
	TriggerCatchUp
	TriggerManual
)

// String returns the human-readable label used in logs.
func (t TriggerType) String() string {
	switch t {
	case TriggerScheduled:
		return "Scheduled"
	case TriggerCatchUp:
		return "CatchUp"
	case TriggerManual:
		return "Manual"
	default:
		return "Unknown"
	}
}

// advancesNextRun reports whether this trigger consumes the schedule slot and
// should advance next_run_time.
func (t TriggerType) advancesNextRun() bool {
	return t == TriggerScheduled || t == TriggerCatchUp
}

func NewExecutor(repo *db.Repository, cfg interface {
	GetLogsDir() string
	GetDefaultTimeout() int
}, notifier notify.Notifier) *Executor {
	return &Executor{
		repo: repo, config: cfg, notifier: notifier,
		active:      make(map[int64]*activeExecution),
		pending:     make(map[int64]completion),
		retryClaims: make(map[int64]retryClaim),
		spawn:       process.Spawn,
	}
}

func (e *Executor) ExecuteJob(job *db.Job, trigger TriggerType) {
	execute, err := e.begin(job, trigger)
	if err != nil && !errors.Is(err, db.ErrJobRunning) {
		log.Printf("Job %s: failed to claim execution: %v", job.Name, err)
	}
	if execute != nil {
		execute()
	}
}

func (e *Executor) execute(job *db.Job, run *db.Run, active *activeExecution, startTime time.Time) {
	logPath := filepath.Join(e.config.GetLogsDir(), job.Name+".log")
	runType := run.Trigger
	log.Printf("[%s] Starting job %s (run %d)", runType, job.Name, run.ID)
	var notification string
	result := completion{runID: run.ID, exitCode: -1, status: db.JobStatusFailed, reason: "execution_interrupted"}
	defer func() {
		if recovered := recover(); recovered != nil {
			result.reason = fmt.Sprintf("executor_panic: %v", recovered)
			log.Printf("Job %s: %s", job.Name, result.reason)
		}
		result.finishedAt = time.Now()
		e.complete(job.ID, active, result)
		if notification != "" {
			e.notifyFailure(job.Name, notification)
		}
	}()

	// Rotate the log if it has grown past 5 MiB so the file never runs away.
	// Newer content goes to <name>.log, the previous content to <name>.log.old.
	// The previous .old is removed first so rotation is atomic-ish even on
	// Windows, where os.Rename refuses to overwrite an existing destination.
	// Any rotation failure is surfaced to stderr (the run still proceeds —
	// a non-rotated oversized log is preferable to a failed run, and the
	// per-run 10 MiB write cap still bounds growth).
	if info, err := os.Stat(logPath); err == nil && info.Size() > 5*1024*1024 {
		oldPath := logPath + ".old"
		if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
			log.Printf("Failed to remove old log %s: %v\n", oldPath, err)
		}
		if err := os.Rename(logPath, oldPath); err != nil {
			log.Printf("Failed to rotate log %s: %v\n", logPath, err)
		}
	}

	// Open the log once and reuse the handle for every write in this run,
	// instead of opening/closing on each append (which is wasteful when a
	// chatty script emits thousands of lines). The file is 0600: script
	// output frequently contains secrets, and a world-readable log would
	// leak them on multi-user machines.
	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		// Fall back to no-op logging rather than aborting the run.
		log.Printf("Failed to open log %s: %v\n", logPath, err)
	}
	if logFile != nil {
		defer logFile.Close()
	}

	// One lock guards the log handle, with two entry points for the two kinds
	// of content:
	//   - writeLog: housekeeping lines (run header/footer, TIMEOUT, spawn
	//     errors). They must land even after the byte cap has cut off script
	//     output — the CLI's log rendering keys off the footer — and they do
	//     not count against the cap.
	//   - writeToLog: script output, subject to the per-run 10 MiB cap.
	var logMu sync.Mutex
	writeLocked := func(content string) {
		if logFile != nil {
			logFile.WriteString(content)
		}
	}
	writeLog := func(content string) {
		logMu.Lock()
		defer logMu.Unlock()
		writeLocked(content)
	}

	// Write run header
	writeLog(fmt.Sprintf(
		"\n================================================================================\n"+
			"[RUN STARTED] | Type: %s | Time: %s\n"+
			"================================================================================\n",
		runType, startTime.Format(time.RFC3339),
	))
	if run.ScheduledAt != nil {
		writeLog(fmt.Sprintf("Run ID: %d | Scheduled: %s | Delay: %.1fs\n", run.ID, time.UnixMilli(*run.ScheduledAt).Format(time.RFC3339), float64(startTime.UnixMilli()-*run.ScheduledAt)/1000))
	} else {
		writeLog(fmt.Sprintf("Run ID: %d\n", run.ID))
	}

	// Spawn process
	if active.ctx.Err() != nil {
		result.reason = context.Cause(active.ctx).Error()
		return
	}
	proc, err := e.spawn(job.ScriptPath)
	if err != nil {
		log.Printf("Failed to spawn job %s: %v\n", job.Name, err)
		status := db.JobStatusFailed
		reason := fmt.Sprintf("failed to spawn: %v", err)
		if errors.Is(err, process.ErrScriptNotFound) {
			// Distinguish "the configured entrypoint is gone" from a generic
			// spawn failure so the task list can show the actionable state.
			status = db.JobStatusMissingScript
			reason = "script not found"
		}
		result.status, result.reason = status, reason
		writeLog(fmt.Sprintf("\nERROR: Failed to spawn: %v\n", err))
		notification = reason
		return
	}

	defer proc.ClosePipes()
	processDone := make(chan struct{})
	watcherDone := make(chan struct{})
	timeoutSec := e.config.GetDefaultTimeout()
	timeout := time.AfterFunc(time.Duration(timeoutSec)*time.Second, func() { active.cancel(errTimeout) })
	defer timeout.Stop()
	go func() {
		defer close(watcherDone)
		select {
		case <-processDone:
			return
		case <-active.ctx.Done():
			select {
			case <-processDone:
				return
			default:
			}
			if err := process.KillTree(proc.PID, false); err != nil {
				log.Printf("Job %s: failed to kill process tree: %v", job.Name, err)
			}
		}
	}()
	if err := e.repo.SetRunPID(run.ID, proc.PID); err != nil {
		log.Printf("Job %s: failed to record PID; stopping child: %v", job.Name, err)
		active.cancel(fmt.Errorf("pid_persistence_failed: %w", err))
	}

	// Stream output
	stdout, stderr := proc.OutputPipes()

	var writtenBytes int64
	const maxRunBytes = 10 * 1024 * 1024 // 10MB
	var truncatedPrinted bool

	writeToLog := func(text string) {
		logMu.Lock()
		defer logMu.Unlock()
		if writtenBytes > maxRunBytes {
			if !truncatedPrinted {
				truncatedPrinted = true
				writeLocked("\n[LOG TRUNCATED: Exceeded 10MB limit]\n")
			}
			return
		}
		writtenBytes += int64(len(text))
		writeLocked(text)
	}

	// Stream stdout and stderr concurrently
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		e.streamToLog(stdout, writeToLog)
	}()
	go func() {
		defer wg.Done()
		e.streamToLog(stderr, writeToLog)
	}()

	// Spawn gives us independent read ends, so Wait can run concurrently
	// with both readers without discarding the last output from the child.
	drained := make(chan struct{})
	go func() {
		wg.Wait()
		close(drained)
	}()
	exitCode, waitErr := proc.Wait()
	timeout.Stop()
	close(processDone)
	<-watcherDone
	cause := context.Cause(active.ctx)
	select {
	case <-drained:
		// All output captured.
	case <-time.After(pipeDrainGrace):
		// The main process is gone but the pipes are still open: a grandchild
		// inherited the write ends and outlived the script. The run's output
		// is complete by definition, so stop waiting on the orphan — force-
		// close the read ends to unblock the readers, then wait for them.
		proc.ClosePipes()
		<-drained
	}

	if waitErr != nil {
		log.Printf("Job %s wait error: %v\n", job.Name, waitErr)
	}

	duration := time.Since(startTime).Seconds()
	// A non-zero exit leaves the row in the failed status (not idle), so the
	// task list shows the failure in red until the next run — the exit code
	// column alone was too easy to miss. Nothing branches on failed vs idle
	// (the duplicate-execution guard only excludes running), so this is purely
	// a presentation-of-truth change.
	finalStatus := db.JobStatusIdle
	if exitCode != 0 {
		finalStatus = db.JobStatusFailed
	}
	result.exitCode, result.status = exitCode, finalStatus
	result.reason = "completed"
	if exitCode != 0 {
		result.reason = fmt.Sprintf("exit code %d", exitCode)
	}
	if cause != nil {
		result.reason = cause.Error()
		result.status = db.JobStatusFailed
		if result.exitCode == 0 {
			result.exitCode = -1
		}
		if errors.Is(cause, errTimeout) {
			writeLog(fmt.Sprintf("\n[TIMEOUT] Job exceeded %ds.\n", timeoutSec))
		} else {
			writeLog(fmt.Sprintf("\n[STOPPED] %s\n", result.reason))
		}
	}

	status := "Success"
	if result.status != db.JobStatusIdle {
		status = "Failed"
	}
	writeLog(fmt.Sprintf(
		"--------------------------------------------------------------------------------\n"+
			"[RUN FINISHED] | Status: %s | Duration: %.1fs | Exit Code: %d | Time: %s\n"+
			"--------------------------------------------------------------------------------\n",
		status, duration, result.exitCode, time.Now().Format(time.RFC3339),
	))

	if result.status == db.JobStatusIdle {
		log.Printf("Job %s completed successfully.\n", job.Name)
	} else {
		log.Printf("Job %s failed: %s", job.Name, result.reason)
		if !errors.Is(cause, errShutdown) && !errors.Is(cause, errCancelled) {
			notification = result.reason
		}
	}
}

// notifyFailure posts a desktop notification for a failed run. It is
// best-effort end to end: the notifier bounds its own attempt, and a backend
// that cannot deliver (headless machine, no notify-send) is reported once on
// the daemon log and then silenced — the notification never delays or
// influences the run's recorded status.
func (e *Executor) notifyFailure(jobName, reason string) {
	if e.notifier == nil {
		return
	}
	if err := e.notifier.NotifyFailure(jobName, reason); err != nil {
		e.notifyWarnOnce.Do(func() {
			log.Printf("Desktop notification failed (further warnings suppressed): %v\n", err)
		})
	}
}

func (e *Executor) streamToLog(r io.Reader, write func(string)) {
	decoder := &process.SmartDecoder{}
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			text := decoder.Decode(buf[:n])
			if text != "" {
				write(text)
			}
		}
		if err != nil {
			text := decoder.Flush()
			if text != "" {
				write(text)
			}
			break
		}
	}
}
