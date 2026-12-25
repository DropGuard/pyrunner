package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newLogsCmd() *cobra.Command {
	var lines int
	var run string
	cmd := &cobra.Command{
		Use:     "logs [name]",
		Short:   "View task logs",
		Example: "  pyrunner logs my-task --run 104\n  pyrunner logs my-task --run 104 -n 20",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if lines < 0 {
				return fmt.Errorf("--lines must be non-negative")
			}
			if cmd.Flags().Changed("run") {
				if len(args) == 0 {
					return fmt.Errorf("--run requires a task name: pyrunner logs <name> --run <ID>")
				}
				id, err := strconv.ParseInt(run, 10, 64)
				if err != nil || id <= 0 {
					return fmt.Errorf("--run must be a positive integer from 'pyrunner history %s'", args[0])
				}
				content, err := client.GetRunLogs(args[0], id, lines)
				if err != nil {
					return err
				}
				renderLogContent(content)
				return nil
			}
			if len(args) == 0 {
				return showAllLogs()
			}
			return showJobLogs(args[0], lines)
		},
	}
	cmd.Flags().StringVar(&run, "run", "", "Select a run by `ID` from 'pyrunner history <name>'")
	cmd.Flags().IntVarP(&lines, "lines", "n", 0, "Show the last N lines of the task log or selected run")
	return cmd
}

func showAllLogs() error {
	logs, err := client.GetAllLogs()
	if err != nil {
		return err
	}
	if len(logs) == 0 {
		printInfo("No tasks found")
		return nil
	}

	printInfo("Last Execution Logs for All Tasks")
	for name, content := range logs {
		fmt.Printf("\n%s\n", boldStyle.Render("── "+name+" ──"))
		if content == "" {
			printWarn("  (no logs)")
			continue
		}
		renderLogContent(content)
	}
	return nil
}

func showJobLogs(name string, lines int) error {
	content, err := client.GetJobLogs(name, lines)
	if err != nil {
		return err
	}
	if content == "" {
		printInfo(fmt.Sprintf("No logs found for '%s'", name))
		return nil
	}
	renderLogContent(content)
	return nil
}

func renderLogContent(content string) {
	for _, line := range strings.Split(content, "\n") {
		switch {
		case strings.Contains(line, "[RUN STARTED]"):
			fmt.Println(successStyle.Bold(true).Render(line))
		case strings.Contains(line, "[RUN FINISHED]"):
			fmt.Println(infoStyle.Bold(true).Render(line))
		case strings.Contains(line, "ERROR"):
			fmt.Println(errorStyle.Render(line))
		default:
			fmt.Println(line)
		}
	}
}
