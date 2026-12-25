package daemon

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduleInvalidExpr(t *testing.T) {
	m := NewCronJobManager()
	defer m.StopAll()

	err := m.Schedule("bad", "not a cron", func() {})
	assert.Error(t, err, "expected error for invalid cron expression")
}

func TestUnschedule(t *testing.T) {
	m := NewCronJobManager()
	defer m.StopAll()

	require.NoError(t, m.Schedule("removeme", "* * * * *", func() {}))
	_, ok := m.activeJobs["removeme"]
	require.True(t, ok, "job should exist")

	m.Unschedule("removeme")
	_, ok = m.activeJobs["removeme"]
	assert.False(t, ok, "job should have been removed")
}

func TestRescheduleReplacesExisting(t *testing.T) {
	m := NewCronJobManager()
	defer m.StopAll()

	var count1, count2 atomic.Int32
	require.NoError(t, m.Schedule("replace", "* * * * *", func() { count1.Add(1) }))
	require.NoError(t, m.Schedule("replace", "* * * * *", func() { count2.Add(1) }))

	assert.Len(t, m.activeJobs, 1, "reschedule should replace, not duplicate")
}

func TestStopAll(t *testing.T) {
	m := NewCronJobManager()

	require.NoError(t, m.Schedule("a", "* * * * *", func() {}))
	require.NoError(t, m.Schedule("b", "* * * * *", func() {}))

	m.StopAll()

	assert.Len(t, m.activeJobs, 0, "all active jobs should be stopped")
}

func TestScheduleAcrossSuspend(t *testing.T) {
	base := time.Date(2026, 12, 17, 8, 53, 0, 0, time.Local)
	for _, tc := range []struct {
		name   string
		resume time.Time
		fires  bool
	}{
		{"resume before noon", base.Add(2*time.Hour + 11*time.Minute), false},
		{"resume after noon", base.Add(5*time.Hour + 18*time.Minute), true},
		{"resume after several days", base.AddDate(0, 0, 3), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewCronJobManager()
			m.now = func() time.Time { return base }
			t.Cleanup(m.StopAll)
			fired := make(chan struct{}, 8)
			require.NoError(t, m.Schedule("daily", "0 12 * * *", func() { fired <- struct{}{} }))

			// The first check after resume uses actual wall time. No elapsed
			// ticks need to be replayed, even after several days asleep.
			m.runDue(tc.resume)
			if !tc.fires {
				assert.Equal(t, time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local), m.activeJobs["daily"].next)
				// Waking before noon still permits today's noon slot.
				m.runDue(time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local))
			}
			select {
			case <-fired:
			case <-time.After(time.Second):
				t.Fatal("due job did not run")
			}
			assert.True(t, m.activeJobs["daily"].next.After(tc.resume))
			for range 10 {
				m.runDue(tc.resume)
			}
			select {
			case <-fired:
				t.Fatal("missed slots were replayed or the same slot ran twice")
			case <-time.After(20 * time.Millisecond):
			}
		})
	}
}

func TestDueSlotIsConsumedBeforeCallbackFinishes(t *testing.T) {
	base := time.Date(2026, 12, 17, 11, 59, 0, 0, time.Local)
	m := NewCronJobManager()
	m.now = func() time.Time { return base }
	t.Cleanup(m.StopAll)
	started := make(chan struct{}, 16)
	release := make(chan struct{})
	defer close(release)
	require.NoError(t, m.Schedule("daily", "0 12 * * *", func() {
		started <- struct{}{}
		<-release
	}))
	now := base.Add(time.Minute)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { m.runDue(now) })
	}
	wg.Wait()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("due job did not start")
	}
	select {
	case <-started:
		t.Fatal("concurrent checks dispatched the same slot twice")
	case <-time.After(20 * time.Millisecond):
	}
	// A slow callback must not block shutdown of the scheduling loop.
	m.StopAll()
}

func TestSchedulerPollingUsesCurrentTime(t *testing.T) {
	base := time.Date(2026, 12, 17, 11, 59, 0, 0, time.Local)
	var clock atomic.Int64
	clock.Store(base.UnixNano())
	m := NewCronJobManager()
	m.now = func() time.Time { return time.Unix(0, clock.Load()) }
	t.Cleanup(m.StopAll)
	fired := make(chan struct{}, 1)
	require.NoError(t, m.Schedule("daily", "0 12 * * *", func() { fired <- struct{}{} }))
	// Simulate wall time jumping past noon while the timer advances only a
	// single short interval. A real long countdown would still be waiting.
	clock.Store(base.Add(3 * time.Hour).UnixNano())
	select {
	case <-fired:
	case <-time.After(5 * scheduleCheckInterval):
		t.Fatal("polling loop did not notice the changed wall clock")
	}
}

func TestScheduleClockMovesBackwards(t *testing.T) {
	base := time.Date(2026, 12, 17, 11, 59, 0, 0, time.Local)
	m := NewCronJobManager()
	m.now = func() time.Time { return base }
	t.Cleanup(m.StopAll)
	fired := make(chan struct{}, 8)
	require.NoError(t, m.Schedule("daily", "0 12 * * *", func() { fired <- struct{}{} }))
	noon := base.Add(time.Minute)
	m.runDue(noon)
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("due job did not run")
	}
	m.runDue(base)
	m.runDue(noon)
	select {
	case <-fired:
		t.Fatal("clock correction replayed an already consumed slot")
	case <-time.After(20 * time.Millisecond):
	}
	// The following day's scheduled run must still fire normally.
	m.runDue(noon.AddDate(0, 0, 1))
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("next day's scheduled run did not fire")
	}
}

func TestScheduleEditAndRemovalAffectDispatch(t *testing.T) {
	base := time.Date(2026, 12, 17, 11, 59, 0, 0, time.Local)
	m := NewCronJobManager()
	m.now = func() time.Time { return base }
	t.Cleanup(m.StopAll)
	fired := make(chan string, 8)
	require.NoError(t, m.Schedule("edited", "0 12 * * *", func() { fired <- "old" }))
	require.NoError(t, m.Schedule("edited", "0 13 * * *", func() { fired <- "new" }))
	require.NoError(t, m.Schedule("deleted", "0 12 * * *", func() { fired <- "deleted" }))
	m.Unschedule("deleted")
	m.runDue(base.Add(time.Minute))
	select {
	case name := <-fired:
		t.Fatalf("removed schedule fired at noon: %s", name)
	case <-time.After(20 * time.Millisecond):
	}
	m.runDue(base.Add(time.Hour + time.Minute))
	select {
	case name := <-fired:
		assert.Equal(t, "new", name)
	case <-time.After(time.Second):
		t.Fatal("edited schedule did not fire at 13:00")
	}
}

func TestScheduleRecoversCallbackPanic(t *testing.T) {
	base := time.Date(2026, 12, 17, 11, 59, 0, 0, time.Local)
	m := NewCronJobManager()
	m.now = func() time.Time { return base }
	t.Cleanup(m.StopAll)
	fired := make(chan struct{}, 2)
	require.NoError(t, m.Schedule("panic", "0 12 * * *", func() {
		defer func() { fired <- struct{}{} }()
		panic("bad task callback")
	}))
	for day := range 2 {
		m.runDue(base.Add(time.Minute).AddDate(0, 0, day))
		select {
		case <-fired:
		case <-time.After(time.Second):
			t.Fatal("callback did not run after a previous panic")
		}
	}
}

func TestInvalidReschedulePreservesSchedule(t *testing.T) {
	m := NewCronJobManager()
	defer m.StopAll()
	require.NoError(t, m.Schedule("daily", "0 12 * * *", func() {}))
	original := m.activeJobs["daily"]
	require.Error(t, m.Schedule("daily", "bad cron", func() {}))
	assert.Same(t, original, m.activeJobs["daily"])
}

func TestSchedulerCanRestartAfterStop(t *testing.T) {
	m := NewCronJobManager()
	defer m.StopAll()
	require.NoError(t, m.Schedule("old", "0 12 * * *", func() {}))
	stopped := m.stopped
	m.StopAll()
	m.StopAll()
	select {
	case <-stopped:
	default:
		t.Fatal("StopAll returned before the polling loop exited")
	}
	require.NoError(t, m.Schedule("new", "0 12 * * *", func() {}))
	assert.NotEqual(t, stopped, m.stopped)
	assert.Len(t, m.activeJobs, 1)
}
