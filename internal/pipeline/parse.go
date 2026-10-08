package pipeline

import (
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"

	"pixelsup-go/internal/compose"
	"pixelsup-go/internal/model"
	"pixelsup-go/internal/timeline"
)

const defaultDigitSeparatorHeight = 12

// Parse converts a supported subtitle source or numbered image directory into sheets and timeline files.
//
// Cues are streamed: each sheet-sized chunk is preprocessed, composed, and
// written before the next chunk is decoded, so peak memory stays proportional
// to one sheet instead of the whole input.
func Parse(opts ParseOptions, progress ProgressFunc) (Result, error) {
	inputInfo, err := os.Stat(opts.Input)
	if err != nil {
		return Result{}, fmt.Errorf("input path not found: %w", err)
	}

	outputDir := opts.Output
	if outputDir == "" {
		if inputInfo.IsDir() {
			outputDir = filepath.Join(filepath.Dir(opts.Input), filepath.Base(opts.Input)+"_out")
		} else {
			ext := filepath.Ext(opts.Input)
			outputDir = strings.TrimSuffix(opts.Input, ext)
		}
	}

	report(progress, "Loading input", 0, 1)
	stream, err := openCueStream(opts.Input, inputInfo)
	if err != nil {
		return Result{}, err
	}
	report(progress, "Loading input", 1, 1)

	next, stop := iter.Pull2(stream.cues)
	defer stop()

	// Pull the first cue before touching the output directory, so empty or
	// undecodable inputs leave existing output untouched.
	first, err, ok := next()
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, errors.New("no subtitle cues decoded from input")
	}

	if err := prepareOutputDir(outputDir); err != nil {
		return Result{}, err
	}

	totalSheets := 0
	if stream.count > 0 {
		totalSheets = (stream.count + opts.Limit - 1) / opts.Limit
	}

	cues := make([]model.SubtitleCue, 0, max(stream.count, 0))
	placements := make(map[int]model.CuePlacement, max(stream.count, 0))
	chunk := make([]model.RenderedCue, 0, opts.Limit)
	sheetsWritten := 0

	flush := func() error {
		if len(chunk) == 0 {
			return nil
		}
		processed, err := preprocessCues(
			chunk,
			opts,
			stream.kind == inputKindImageDir,
			func(done, total int) { report(progress, "Preprocessing", done, total) },
		)
		if err != nil {
			return err
		}

		sheetIdx := sheetsWritten + 1
		sheet, sheetPlacements, err := compose.ComposeSheet(processed, sheetIdx, defaultDigitSeparatorHeight, opts.Layout)
		if err != nil {
			return fmt.Errorf("compose output: %w", err)
		}
		// When the cue count is unknown (SUP), report the sheets written so far
		// as the running total so progress still terminates at N/N.
		sheetTotal := totalSheets
		if sheetTotal < sheetIdx {
			sheetTotal = sheetIdx
		}
		report(progress, "Composing sheets", sheetIdx, sheetTotal)

		if err := writePNG(filepath.Join(outputDir, sheet.Name), sheet.Image); err != nil {
			return fmt.Errorf("write %s: %w", sheet.Name, err)
		}
		sheetsWritten++
		report(progress, "Writing sheets", sheetsWritten, sheetTotal)

		for index, placement := range sheetPlacements {
			placements[index] = placement
		}
		for _, rc := range processed {
			cues = append(cues, rc.Cue)
		}
		chunk = chunk[:0]
		return nil
	}

	chunk = append(chunk, first)
	for {
		if len(chunk) == opts.Limit {
			if err := flush(); err != nil {
				return Result{}, err
			}
		}
		rc, err, ok := next()
		if err != nil {
			return Result{}, err
		}
		if !ok {
			break
		}
		chunk = append(chunk, rc)
	}
	if err := flush(); err != nil {
		return Result{}, err
	}

	if err := timeline.WriteSRT(cues, placements, filepath.Join(outputDir, "timeline.srt")); err != nil {
		return Result{}, fmt.Errorf("write timeline.srt: %w", err)
	}
	if err := timeline.WriteMappingJSON(cues, placements, filepath.Join(outputDir, "mapping.json")); err != nil {
		return Result{}, fmt.Errorf("write mapping.json: %w", err)
	}

	return Result{OutputDir: outputDir, Count: sheetsWritten}, nil
}
