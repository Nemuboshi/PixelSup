package pipeline

import (
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"

	"pixelsup-go/internal/model"
	"pixelsup-go/internal/timeline"
)

// exportBatchSize bounds how many decoded frames are held while PNG writes run
// in parallel.
const exportBatchSize = 32

// Export writes one image per subtitle cue and emits matching timeline files.
//
// Cues are streamed and written in batches, so peak memory stays proportional
// to one batch instead of the whole input.
func Export(opts ExportOptions, progress ProgressFunc) (Result, error) {
	inputInfo, err := os.Stat(opts.Input)
	if err != nil {
		return Result{}, fmt.Errorf("input path not found: %w", err)
	}
	if inputInfo.IsDir() {
		return Result{}, errors.New("export input must be .sup or .idx")
	}

	outputDir := opts.Output
	if outputDir == "" {
		ext := filepath.Ext(opts.Input)
		outputDir = strings.TrimSuffix(opts.Input, ext)
	}

	report(progress, "Loading input", 0, 1)
	stream, err := openCueStream(opts.Input, inputInfo)
	if err != nil {
		return Result{}, err
	}
	if stream.kind != inputKindSUP && stream.kind != inputKindIDX {
		return Result{}, errors.New("export input must be .sup or .idx")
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
	if err := prepareExportOutputDir(outputDir); err != nil {
		return Result{}, err
	}

	cues := make([]model.SubtitleCue, 0, max(stream.count, 0))
	placements := make(map[int]model.CuePlacement, max(stream.count, 0))
	batch := make([]model.RenderedCue, 0, exportBatchSize)
	written := 0

	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := parallelFor(len(batch), func(i int) error {
			imageName := fmt.Sprintf("cue_%05d.png", batch[i].Cue.Index)
			if err := writePNG(filepath.Join(outputDir, imageName), batch[i].Frame); err != nil {
				return fmt.Errorf("write %s: %w", imageName, err)
			}
			return nil
		}); err != nil {
			return err
		}
		for _, rc := range batch {
			placements[rc.Cue.Index] = model.CuePlacement{
				SheetName:       fmt.Sprintf("cue_%05d.png", rc.Cue.Index),
				PositionInSheet: 1,
			}
			cues = append(cues, rc.Cue)
		}
		written += len(batch)
		// When the cue count is unknown (SUP), report cues written so far as
		// the running total so progress still terminates at N/N.
		total := stream.count
		if total < written {
			total = written
		}
		report(progress, "Writing cues", written, total)
		batch = batch[:0]
		return nil
	}

	batch = append(batch, first)
	for {
		if len(batch) == exportBatchSize {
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
		batch = append(batch, rc)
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

	return Result{OutputDir: outputDir, Count: len(cues)}, nil
}
