package cli

import (
	"errors"
	"fmt"
	"io"

	"pixelsup-go/internal/ocr"
)

// OCRRunFunc executes the OCR stage over a parse/export output directory. It
// is a field on RootCommand so tests inject fakes per command instance instead
// of mutating package-level variables.
type OCRRunFunc func(outputDir, configPath string, strict bool, responseDumpDir string, progressCB ocr.ProgressFunc) (string, error)

func runOCRCommand(args []string, out io.Writer, runOCR OCRRunFunc) error {
	if helpFlagPresent(args) {
		writeOCRUsage(out)
		return nil
	}

	outputDir := ""
	configPath := "ocr_config.yaml"
	responseDumpDir := ""
	strict := false
	positionals, err := parseCommandFlags("ocr", args, []flagSpec{
		{names: []string{"--config"}, takesValue: true, set: func(v string) error { configPath = v; return nil }},
		{names: []string{"--strict"}, set: func(string) error { strict = true; return nil }},
		{names: []string{"--dump-paddle-responses"}, takesValue: true, set: func(v string) error { responseDumpDir = v; return nil }},
	})
	if err != nil {
		return err
	}

	switch len(positionals) {
	case 0:
		return errors.New("ocr requires one output directory argument")
	case 1:
		outputDir = positionals[0]
	default:
		return errors.New("ocr requires exactly one output directory")
	}

	progress := func(done, total int, _ string) {
		progressLine(out, "OCR", done, total)
	}
	outPath, err := runOCR(outputDir, configPath, strict, responseDumpDir, progress)
	if err != nil {
		return err
	}
	progressDone(out)
	_, _ = fmt.Fprintf(out, "OCR timeline written to: %s\n", outPath)
	return nil
}

func writeOCRUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  pixelsup ocr <output_dir> [--config <yaml>] [--strict] [--dump-paddle-responses <dir>]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Options:")
	_, _ = fmt.Fprintln(w, "  --config <yaml>  OCR config file path. Default: ./ocr_config.yaml")
	_, _ = fmt.Fprintln(w, "  --strict         Require OCR split line count to match expected count; retry up to 5 times")
	_, _ = fmt.Fprintln(w, "  --dump-paddle-responses <dir>  Save PaddleOCR HTTP responses as per-sheet JSONL files")
	_, _ = fmt.Fprintln(w, "  -h, --help       Show ocr help")
}
