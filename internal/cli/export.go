package cli

import (
	"errors"
	"fmt"
	"io"

	"pixelsup-go/internal/pipeline"
)

// runExportCommand parses flags and delegates per-cue export to the pipeline package.
func runExportCommand(args []string, out io.Writer) error {
	if helpFlagPresent(args) {
		writeExportUsage(out)
		return nil
	}

	opts, err := parseExportArgs(args)
	if err != nil {
		return err
	}

	result, err := pipeline.Export(
		pipeline.ExportOptions{Input: opts.input, Output: opts.output},
		func(stage string, done, total int) {
			progressLine(out, stage, done, total)
			if done == total {
				progressDone(out)
			}
		},
	)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(out, "Exported %d cue images in %s\n", result.Count, result.OutputDir)
	return nil
}

type exportOptions struct {
	input  string
	output string
}

func parseExportArgs(args []string) (exportOptions, error) {
	opts := exportOptions{}
	inputs, err := parseCommandFlags("export", args, []flagSpec{
		{names: []string{"-o", "--output"}, takesValue: true, set: func(v string) error { opts.output = v; return nil }},
	})
	if err != nil {
		return opts, err
	}

	if len(inputs) != 1 {
		return opts, errors.New("export requires exactly one input path")
	}
	opts.input = inputs[0]
	return opts, nil
}

func writeExportUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  pixelsup export <input.sup|input.idx> [-o <outdir>]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Options:")
	_, _ = fmt.Fprintln(w, "  -o, --output <outdir>  Output directory. Default derived from input path")
	_, _ = fmt.Fprintln(w, "  -h, --help             Show export help")
}
