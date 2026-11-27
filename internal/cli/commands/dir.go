package commands

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"
)

func newDirCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dir [task]",
		Short: "Print the directory of task scripts",
		Long: "Print the directory where task scripts live. Without an argument, prints the root directory holding the repositories cloned for tasks added from a URL. " +
			"With a task name, prints the directory containing that task's script (a locally added task may live anywhere on disk).",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Raw one-line output, deliberately unstyled: the command exists
			// to feed shell substitution like cd $(pyrunner dir <task>).
			if len(args) == 0 {
				fmt.Println(cfg.ReposDir)
				return nil
			}

			name := args[0]
			jobs, err := client.ListJobs()
			if err != nil {
				return err
			}
			for _, job := range jobs {
				if n, _ := job["name"].(string); n == name {
					scriptPath, _ := job["script_path"].(string)
					fmt.Println(filepath.Dir(scriptPath))
					return nil
				}
			}
			return fmt.Errorf("Task '%s' not found", name)
		},
	}
	return cmd
}
