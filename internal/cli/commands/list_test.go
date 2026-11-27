package commands

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testJobs() []map[string]interface{} {
	return []map[string]interface{}{
		{
			"name":           "nightly-etl-sales-warehouse-sync",
			"status":         "failed",
			"last_exit_code": float64(3),
			"cron":           "0 2 * * *",
			"last_run_time":  float64(1_000_000_000_000), // replaced per test with real offsets
			"next_run_time":  float64(1_000_000_000_000),
		},
		{
			"name":   "weekly",
			"status": "idle",
			"cron":   "0 9 * * 1",
		},
	}
}

// TestRelPast pins the compact past-time rendering.
func TestRelPast(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.Local)
	ms := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }

	assert.Equal(t, "just now", relPast(ms(30*time.Second), now))
	assert.Equal(t, "5m ago", relPast(ms(5*time.Minute), now))
	assert.Equal(t, "3h ago", relPast(ms(3*time.Hour), now))
	assert.Equal(t, "12d ago", relPast(ms(12*24*time.Hour), now))
	// Past a month, relative strings get vague — fall back to the exact date.
	assert.Equal(t, "2026-10-02", relPast(ms(56*24*time.Hour), now))
}

// TestRelFuture pins the compact future-time rendering.
func TestRelFuture(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.Local)
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }

	assert.Equal(t, "in 45s", relFuture(ms(45*time.Second), now))
	assert.Equal(t, "in 5m", relFuture(ms(5*time.Minute), now))
	assert.Equal(t, "in 3h", relFuture(ms(3*time.Hour), now))
	assert.Equal(t, "in 12d", relFuture(ms(12*24*time.Hour), now))
	assert.Equal(t, "2027-01-20", relFuture(ms(54*24*time.Hour), now))
	// A non-positive difference means the slot is overdue (daemon was down).
	assert.Equal(t, "overdue", relFuture(ms(-time.Minute), now))
}

// TestRenderJobsTableWideKeepsAllColumns checks that unknown width (piped
// output) and generous terminals render every column, name fully intact.
func TestRenderJobsTableWideKeepsAllColumns(t *testing.T) {
	jobs := testJobs()

	for _, avail := range []int{0, 200} {
		out := renderJobsTable(jobs, time.Now(), avail)
		assert.Contains(t, out, "NEXT RUN", "avail=%d: no column should be dropped", avail)
		assert.Contains(t, out, "LAST RUN", "avail=%d: no column should be dropped", avail)
		assert.Contains(t, out, "nightly-etl-sales-warehouse-sync", "avail=%d: name must never truncate", avail)
	}
}

// TestRenderJobsTableDropsColumnsBeforeWrapping checks the narrowing behavior:
// low-priority columns give way, NAME and STATUS stay. A long name must still
// come out whole — that is the whole point of the adaptation.
func TestRenderJobsTableDropsColumnsBeforeWrapping(t *testing.T) {
	jobs := testJobs()

	// 60 cols: everything except NAME/STATUS/CRON must give way, and every
	// rendered line must actually fit — a wrapped row is the bug this
	// exists to fix.
	out := renderJobsTable(jobs, time.Now(), 60)
	assert.NotContains(t, out, "NEXT RUN", "a 60-col terminal must drop NEXT RUN")
	assert.NotContains(t, out, "LAST RUN", "a 60-col terminal must drop LAST RUN")
	assert.NotContains(t, out, "EXIT", "a 60-col terminal must drop EXIT")
	assert.Contains(t, out, "CRON", "CRON should survive at 60 cols")
	assert.Contains(t, out, "nightly-etl-sales-warehouse-sync", "name must never truncate")
	assert.Contains(t, out, "● failed", "STATUS must never be dropped")
	for line := range strings.SplitSeq(out, "\n") {
		w := lipgloss.Width(line)
		assert.LessOrEqual(t, w, 60, "rendered line overflows 60 cols: %q (width %d)", line, w)
	}
}

// TestRenderJobsTableFloorIsNameAndStatus pins the floor: on an ultra-narrow
// terminal (or with an extreme name) only NAME and STATUS remain. The row may
// still exceed the width — a 32-char name cannot fit 40 cols — but that is
// the right outcome: truncating the name would hide the very string users
// copy into subcommands.
func TestRenderJobsTableFloorIsNameAndStatus(t *testing.T) {
	jobs := testJobs()

	out := renderJobsTable(jobs, time.Now(), 40)
	assert.NotContains(t, out, "CRON", "a 40-col terminal with a long name drops down to the floor")
	assert.Contains(t, out, "nightly-etl-sales-warehouse-sync")
	assert.Contains(t, out, "● failed")
}

// TestTerminalWidthUsesColumnsEnv pins the explicit override path. The ioctl
// path needs a real TTY and is exercised by running the CLI in a terminal.
func TestTerminalWidthUsesColumnsEnv(t *testing.T) {
	t.Setenv("COLUMNS", "42")
	width, ok := terminalWidth()
	require.True(t, ok, "an explicit COLUMNS must enable adaptation")
	assert.Equal(t, 42, width)

	t.Setenv("COLUMNS", "0")
	_, ok = terminalWidth()
	assert.False(t, ok, "a bogus COLUMNS must not enable adaptation")
}
