package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/owainlewis/machinist/internal/ship"
	"github.com/spf13/cobra"
)

func newApprovalPreviewCommand(options *commandOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "approval-preview",
		Short: "Preview merge approval groups from a local JSON snapshot; never merge",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return runApprovalReport(options, ship.PreviewApprovals)
		},
	}
	command.AddCommand(&cobra.Command{
		Use:   "recheck",
		Short: "Compare selected PRs with fresh local evidence; never merge",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return runApprovalReport(options, ship.RecheckApprovals)
		},
	})
	return command
}

func runApprovalReport[Input, Report any](options *commandOptions, reportFor func(Input) (Report, error)) error {
	const maxSnapshot = 4 << 20
	input := &io.LimitedReader{R: options.stdin, N: maxSnapshot + 1}
	decoder := json.NewDecoder(input)
	decoder.DisallowUnknownFields()
	var snapshot Input
	if err := decoder.Decode(&snapshot); err != nil {
		return fmt.Errorf("cannot read approval snapshot: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF || input.N < 1 {
		return fmt.Errorf("approval snapshot must be one JSON object of at most 4 MiB")
	}
	report, err := reportFor(snapshot)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(options.stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
