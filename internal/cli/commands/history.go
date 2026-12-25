package commands

import (
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

func newHistoryCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "history <name>",
		Short: "Show recent runs, schedule delays and outcomes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			runs, err := client.History(args[0], limit)
			if err != nil {
				return err
			}
			if len(runs) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "No recorded runs for %s.\n", args[0])
				return nil
			}
			out := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(out, "RUN\tTRIGGER\tSCHEDULED\tSTARTED\tDELAY\tFINISHED\tSTATUS\tEXIT\tREASON")
			for _, run := range runs {
				delay, exit := "-", "-"
				if run.ScheduledAt != nil {
					delay = (time.Duration(run.StartedAt-*run.ScheduledAt) * time.Millisecond).String()
				}
				if run.ExitCode != nil {
					exit = fmt.Sprint(*run.ExitCode)
				}
				fmt.Fprintf(out, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", run.ID, run.Trigger, runTime(run.ScheduledAt), runTime(&run.StartedAt), delay, runTime(run.FinishedAt), run.Status, exit, run.Reason)
			}
			return out.Flush()
		},
	}
	cmd.Flags().IntVarP(&limit, "limit", "n", 20, "Number of records (1–1000)")
	return cmd
}

func runTime(ms *int64) string {
	if ms == nil {
		return "-"
	}
	return time.UnixMilli(*ms).Format(time.DateTime)
}
