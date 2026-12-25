package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/DropGuard/pyrunner/internal/db"
)

var (
	errShutdown  = errors.New("daemon_shutdown")
	errCancelled = errors.New("cancelled")
	errTimeout   = errors.New("timeout")
)

type activeExecution struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{}
}

type retryClaim struct {
	job     *db.Job
	trigger TriggerType
}

type completion struct {
	runID      int64
	exitCode   int
	status     db.JobStatus
	reason     string
	finishedAt time.Time
}

// Admission is synchronous even for manual fire-and-forget requests. Once the
// API acknowledges a run, delete, kill and shutdown can all see the same owner.
func (e *Executor) begin(job *db.Job, trigger TriggerType) (func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopping {
		return nil, errShutdown
	}
	e.retryPendingLocked()
	now := time.Now()
	var nextRun *int64
	if trigger.advancesNextRun() {
		next, err := CalculateNextRun(job.Cron, now)
		if err != nil {
			return nil, err
		}
		n := next.UnixMilli()
		nextRun = &n
	}
	claimed, run, err := e.repo.BeginRun(job, trigger.String(), now, nextRun)
	if err != nil {
		if trigger.advancesNextRun() {
			e.retryClaims[job.ID] = retryClaim{job, trigger}
		}
		return nil, err
	}
	if claimed == nil {
		if run != nil {
			log.Printf("Job %s: skipped (%s)", job.Name, run.Reason)
			return nil, db.ErrJobRunning
		}
		return nil, nil // removed, superseded, or already consumed
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	active := &activeExecution{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	e.active[job.ID] = active
	e.wg.Add(1)
	return func() { e.execute(claimed, run, active, now) }, nil
}

func (e *Executor) complete(jobID int64, active *activeExecution, result completion) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pending[result.runID] = result
	e.retryPendingLocked()
	delete(e.active, jobID)
	active.cancel(nil)
	close(active.done)
	e.wg.Done()
}

func (e *Executor) retryPendingLocked() {
	for id, result := range e.pending {
		if err := e.repo.FinishRun(id, result.exitCode, result.status, result.reason, result.finishedAt); err != nil {
			log.Printf("Run %d: result persistence failed; will retry: %v", id, err)
			continue
		}
		delete(e.pending, id)
	}
}

// RetryPending repairs transient result-write failures without rerunning scripts.
func (e *Executor) RetryPending() {
	e.mu.Lock()
	e.retryPendingLocked()
	claims := e.retryClaims
	if len(claims) == 0 {
		e.mu.Unlock()
		return
	}
	e.retryClaims = make(map[int64]retryClaim)
	e.mu.Unlock()
	for _, claim := range claims {
		go e.ExecuteJob(claim.job, claim.trigger)
	}
}

// Cancel also covers the interval before Spawn has returned or a PID is stored.
func (e *Executor) Cancel(jobID int64) bool {
	e.mu.Lock()
	active := e.active[jobID]
	if active != nil {
		active.cancel(errCancelled)
	}
	e.mu.Unlock()
	if active == nil {
		return false
	}
	<-active.done
	return true
}

func (e *Executor) CancelAll() int {
	e.mu.Lock()
	running := make([]*activeExecution, 0, len(e.active))
	for _, active := range e.active {
		active.cancel(errCancelled)
		running = append(running, active)
	}
	e.mu.Unlock()
	for _, active := range running {
		<-active.done
	}
	return len(running)
}

// StopAccepting closes admission before waiting, so no late callback or HTTP run can
// create a process after the shutdown snapshot. Executors finish before DB close.
func (e *Executor) StopAccepting() {
	e.mu.Lock()
	e.stopping = true
	for _, active := range e.active {
		active.cancel(errShutdown)
	}
	e.mu.Unlock()
}

func (e *Executor) Shutdown() error {
	e.StopAccepting()
	e.wg.Wait()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.retryPendingLocked()
	if len(e.pending) > 0 {
		return fmt.Errorf("%d execution results could not be persisted", len(e.pending))
	}
	return nil
}
