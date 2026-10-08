package cli

import (
	"errors"
	"fmt"
	"io"
	"strconv"

	"pixelsup-go/internal/compose"
	"pixelsup-go/internal/pipeline"
)

type parserOptions struct {
	input      string
	output     string
	limit      int
	maxWidth   int
	padding    int
	layout     compose.SheetLayout
	forceWhite bool
}

// runParserCommand parses flags and delegates the actual work to the pipeline package.
func runParserCommand(args []string, out io.Writer) error {
	if helpFlagPresent(args) {
		writeParserUsage(out)
		return nil
	}

	opts, err := parseParserArgs(args)
	if err != nil {
		return err
	}
	if err := validateParserOptions(opts); err != nil {
		return err
	}

	result, err := pipeline.Parse(
		pipeline.ParseOptions{
			Input:      opts.input,
			Output:     opts.output,
			Limit:      opts.limit,
			MaxWidth:   opts.maxWidth,
			Padding:    opts.padding,
			Layout:     opts.layout,
			ForceWhite: opts.forceWhite,
		},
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

	_, _ = fmt.Fprintf(out, "Generated %d sheets in %s\n", result.Count, result.OutputDir)
	return nil
}

func parseParserArgs(args []string) (parserOptions, error) {
	opts := parserOptions{limit: 6, maxWidth: 1080, padding: 10, layout: compose.LayoutDigits}
	intFlag := func(dst *int, errMsg string) func(string) error {
		return func(value string) error {
			n, err := strconv.Atoi(value)
			if err != nil {
				return errors.New(errMsg)
			}
			*dst = n
			return nil
		}
	}

	inputs, err := parseCommandFlags("parse", args, []flagSpec{
		{names: []string{"-o", "--output"}, takesValue: true, set: func(v string) error { opts.output = v; return nil }},
		{names: []string{"--limit"}, takesValue: true, set: intFlag(&opts.limit, "--limit must be an integer")},
		{names: []string{"--layout"}, takesValue: true, set: func(v string) error { opts.layout = compose.SheetLayout(v); return nil }},
		{names: []string{"--max-width"}, takesValue: true, set: intFlag(&opts.maxWidth, "--max-width must be an integer")},
		{names: []string{"--padding"}, takesValue: true, set: intFlag(&opts.padding, "--padding must be an integer")},
		{names: []string{"--force-white"}, set: func(string) error { opts.forceWhite = true; return nil }},
	})
	if err != nil {
		return opts, err
	}

	if len(inputs) != 1 {
		return opts, errors.New("parse requires exactly one input path")
	}
	opts.input = inputs[0]
	return opts, nil
}

func validateParserOptions(opts parserOptions) error {
	if opts.limit <= 0 {
		return errors.New("--limit must be > 0")
	}
	if opts.maxWidth <= 0 {
		return errors.New("--max-width must be > 0")
	}
	if opts.padding < 0 {
		return errors.New("--padding must be >= 0")
	}
	if opts.layout != compose.LayoutDigits && opts.layout != compose.LayoutNoRowIndex {
		return fmt.Errorf("--layout must be one of: %s, %s", compose.LayoutDigits, compose.LayoutNoRowIndex)
	}
	return nil
}

func writeParserUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  pixelsup parse <input.sup|input.idx|image_dir> [-o <outdir>] [--limit N] [--layout digits|no-row-index] [--max-width N] [--padding N] [--force-white]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Options:")
	_, _ = fmt.Fprintln(w, "  -o, --output <outdir>  Output directory. Default derived from input path")
	_, _ = fmt.Fprintln(w, "  --limit <n>             Max cues per sheet. Default: 6")
	_, _ = fmt.Fprintln(w, "  --layout <mode>         Sheet layout: digits (default) or no-row-index")
	_, _ = fmt.Fprintln(w, "  --max-width <n>         Max cue width after resize. Default: 1080")
	_, _ = fmt.Fprintln(w, "  --padding <n>           Extra transparent padding around cue. Default: 10")
	_, _ = fmt.Fprintln(w, "  --force-white           Force foreground pixels to white")
}
