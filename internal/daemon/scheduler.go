package daemon

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

// scheduleCheckInterval bounds the delay after resume or a wall-clock change.
// Long Go timers pause during suspend on some platforms, so waiting for the
// whole interval until the next cron slot can delay a job by hours.
const scheduleCheckInterval = time.Second

type scheduledJob struct {
	schedule cron.Schedule
	next     time.Time
	job      cron.Job
}

// CronJobManager manages cron schedules using periodic wall-clock checks.
type CronJobManager struct {
	mu         sync.Mutex
	activeJobs map[string]*scheduledJob
	parser     cron.Parser
	wrapJob    cron.JobWrapper
	now        func() time.Time
	stop       chan struct{}
	stopped    chan struct{}
}

func NewCronJobManager() *CronJobManager {
	// Recover turns a panic inside a job closure into a logged error instead
	// of an unrecovered goroutine panic that would crash the whole daemon.
	// A scheduler daemon is expected to survive a bad run and keep the rest
	// of the schedule going.
	logger := cron.PrintfLogger(log.Default())
	return &CronJobManager{
		activeJobs: make(map[string]*scheduledJob),
		parser:     cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow),
		wrapJob:    cron.Recover(logger),
		now:        time.Now,
	}
}

// Schedule registers a cron job. If a job with the same name already exists,
// it is replaced only after the new expression has been validated.
func (m *CronJobManager) Schedule(name, expr string, fn func()) error {
	return m.ScheduleAt(name, expr, time.Time{}, fn)
}

// ScheduleAt keeps the persisted first slot even if registration crosses its
// deadline or a script-only edit occurs before the next clock check.
func (m *CronJobManager) ScheduleAt(name, expr string, first time.Time, fn func()) error {
	schedule, err := m.parser.Parse(expr)
	if err != nil {
		return fmt.Errorf("invalid cron %q: %w", expr, err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if first.IsZero() {
		first = schedule.Next(m.now())
	}
	m.activeJobs[name] = &scheduledJob{
		schedule: schedule,
		next:     first,
		job:      m.wrapJob(cron.FuncJob(fn)),
	}
	if m.stop == nil {
		m.stop = make(chan struct{})
		m.stopped = make(chan struct{})
		go m.run(m.stop, m.stopped)
	}
	return nil
}

// run uses ticks only as wake-up signals. The timestamp delivered by a ticker
// may be stale after a suspended or busy process resumes; always read the
// current wall clock instead of counting ticks or using the tick timestamp.
func (m *CronJobManager) run(stop, stopped chan struct{}) {
	ticker := time.NewTicker(scheduleCheckInterval)
	defer ticker.Stop()
	defer close(stopped)
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			m.runDue(m.now())
		}
	}
}

func (m *CronJobManager) runDue(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, entry := range m.activeJobs {
		if entry.next.IsZero() || entry.next.After(now) {
			continue
		}
		// Consume the slot before dispatch, even if the callback is still
		// starting or running at the next check. Multiple missed occurrences
		// are coalesced into one run, followed by the next future occurrence.
		entry.next = entry.schedule.Next(now)
		go entry.job.Run()
	}
}

// Unschedule removes a cron job by name. Already-dispatched runs may finish.
func (m *CronJobManager) Unschedule(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.activeJobs, name)
}

// StopAll clears all schedules and waits for the polling loop to stop, without
// waiting for already-dispatched runs. A later Schedule starts a new loop.
func (m *CronJobManager) StopAll() {
	m.mu.Lock()
	clear(m.activeJobs)
	stopped := m.stopped
	if m.stop != nil {
		close(m.stop)
		m.stop = nil
	}
	m.mu.Unlock()
	if stopped != nil {
		<-stopped
	}
}

// CalculateNextRun computes the next run time for a cron expression.
func CalculateNextRun(expr string, baseTime time.Time) (time.Time, error) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	schedule, err := parser.Parse(expr)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse cron %q: %w", expr, err)
	}
	next := schedule.Next(baseTime)
	if next.IsZero() {
		return time.Time{}, fmt.Errorf("cron %q has no future occurrence", expr)
	}
	return next, nil
}
