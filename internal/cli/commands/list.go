package commands

import (
	"fmt"
	"strconv"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"github.com/spf13/cobra"
)

func newListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List all scheduled tasks",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			jobs, err := client.ListJobs()
			if err != nil {
				return err
			}
			if len(jobs) == 0 {
				printInfo("No tasks found. Use 'pyrunner add' to create one.")
				return nil
			}
			width, _ := terminalWidth()
			fmt.Println(renderJobsTable(jobs, time.Now(), width))
			return nil
		},
	}
	return cmd
}

// column is one table column with its cells already extracted (one per job).
type column struct {
	header string
	cells  []string
}

// buildColumns extracts every column's cells from the raw job maps. Pure
// function so rendering stays separate from the command plumbing.
func buildColumns(jobs []map[string]interface{}, now time.Time) []column {
	name := make([]string, len(jobs))
	status := make([]string, len(jobs))
	exit := make([]string, len(jobs))
	cron := make([]string, len(jobs))
	lastRun := make([]string, len(jobs))
	nextRun := make([]string, len(jobs))
	for i, job := range jobs {
		name[i], _ = job["name"].(string)
		s, _ := job["status"].(string)
		status[i] = "● " + s
		if ec, ok := job["last_exit_code"].(float64); ok {
			exit[i] = strconv.Itoa(int(ec))
		} else {
			exit[i] = "-"
		}
		cron[i], _ = job["cron"].(string)
		if lrt, ok := job["last_run_time"].(float64); ok && lrt > 0 {
			lastRun[i] = relPast(int64(lrt), now)
		} else {
			lastRun[i] = "-"
		}
		if nrt, ok := job["next_run_time"].(float64); ok && nrt > 0 {
			nextRun[i] = relFuture(int64(nrt), now)
		} else {
			nextRun[i] = "-"
		}
	}
	return []column{
		{"NAME", name},
		{"STATUS", status},
		{"EXIT", exit},
		{"CRON", cron},
		{"LAST RUN", lastRun},
		{"NEXT RUN", nextRun},
	}
}

// droppedColumns lists the columns in the order they leave as the terminal
// narrows. NAME and STATUS are never dropped — the name is what users copy
// into subcommands like `pyrunner logs <name>`, and status is the point of
// the list. EXIT leaves before CRON: a stale exit code is transient info,
// the schedule is the task's identity.
var droppedColumns = []string{"NEXT RUN", "LAST RUN", "EXIT", "CRON"}

// fitColumns returns the columns that fit avail (0 = unknown width, keep all).
// The gap between columns is PaddingRight(2), matching the render style.
func fitColumns(cols []column, avail int) []column {
	if avail <= 0 {
		return cols
	}
	for len(cols) > 2 && columnsWidth(cols) > avail {
		// Drop exactly one column per pass — the highest-priority one still
		// present — then re-measure, so we never cut more than needed.
		dropped := false
		for _, header := range droppedColumns {
			for i, c := range cols {
				if c.header == header {
					cols = append(cols[:i], cols[i+1:]...)
					dropped = true
					break
				}
			}
			if dropped {
				break
			}
		}
		if !dropped {
			break // only NAME and STATUS remain; they never leave
		}
	}
	return cols
}

// columnsWidth sums each column's widest cell (or header) plus the 2-char gap.
func columnsWidth(cols []column) int {
	total := 0
	for _, c := range cols {
		w := lipgloss.Width(c.header)
		for _, cell := range c.cells {
			if cw := lipgloss.Width(cell); cw > w {
				w = cw
			}
		}
		total += w + 2
	}
	return total
}

// renderJobsTable builds the task table. avail is the terminal width to fit;
// 0 (unknown, e.g. piped output) renders every column.
func renderJobsTable(jobs []map[string]interface{}, now time.Time, avail int) string {
	cols := fitColumns(buildColumns(jobs, now), avail)

	statusIdx := -1
	for i, c := range cols {
		if c.header == "STATUS" {
			statusIdx = i
		}
	}

	t := table.New().
		Border(lipgloss.NormalBorder()).
		// Keep the original minimal look: header + separator line,
		// no outer box, no vertical column rules. New() defaults all
		// borders on, so turn everything else off explicitly.
		BorderTop(false).
		BorderBottom(false).
		BorderLeft(false).
		BorderRight(false).
		BorderColumn(false).
		BorderHeader(true).
		StyleFunc(func(row, col int) lipgloss.Style {
			// Column gap; the library computes widths from the styled
			// cells, so padding never clashes with ANSI colors.
			st := lipgloss.NewStyle().PaddingRight(2)
			if row == table.HeaderRow {
				return st
			}
			// STATUS may move when columns are dropped, so find it by
			// header rather than hardcoding an index.
			if col == statusIdx {
				switch status, _ := jobs[row]["status"].(string); status {
				case "running":
					return st.Foreground(lipgloss.Color("11")) // yellow
				case "failed", "missing_script":
					return st.Foreground(lipgloss.Color("9")) // red
				default:
					return st.Foreground(lipgloss.Color("10")) // green
				}
			}
			return st
		})

	headers := make([]string, len(cols))
	for i, c := range cols {
		headers[i] = c.header
	}
	t.Headers(headers...)
	for i := range jobs {
		cells := make([]string, len(cols))
		for j, c := range cols {
			cells[j] = c.cells[i]
		}
		t.Row(cells...)
	}

	return t.Render()
}

// relPast renders a past timestamp compactly: "just now", "5m ago", "3h ago",
// "12d ago", falling back to a short date past a month — month-granularity
// relative strings ("2 months ago") would eat exactly the width this format
// exists to save, while the date stays exact.
func relPast(ms int64, now time.Time) string {
	t := time.UnixMilli(ms)
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	if d >= 30*24*time.Hour {
		return t.Format("2006-01-02")
	}
	if d < time.Minute {
		return "just now"
	}
	return shortDur(d) + " ago"
}

// relFuture is the mirror for scheduled times: "in 45s", "in 5m", "in 3h",
// "in 12d", short date past a month. A non-positive difference means the slot
// is overdue (daemon was down and catch-up hasn't fired yet) — say so.
func relFuture(ms int64, now time.Time) string {
	t := time.UnixMilli(ms)
	d := t.Sub(now)
	if d <= 0 {
		return "overdue"
	}
	if d >= 30*24*time.Hour {
		return t.Format("2006-01-02")
	}
	return "in " + shortDur(d)
}

// shortDur renders a duration as its coarsest meaningful unit: "45s", "5m",
// "3h", "12d". Sub-minute precision is noise for a cron scheduler.
func shortDur(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	case d >= time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	case d >= time.Minute:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	default:
		return strconv.Itoa(int(d/time.Second)) + "s"
	}
}
