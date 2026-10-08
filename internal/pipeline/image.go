package pipeline

import (
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	"pixelsup-go/internal/imageops"
	"pixelsup-go/internal/model"
)

// parallelFor runs fn(i) for i in [0, n) across CPU-bound workers and returns
// the first error encountered. Cues are independent, so fan-out is safe.
func parallelFor(n int, fn func(i int) error) error {
	if n <= 0 {
		return nil
	}
	workers := min(runtime.NumCPU(), n)
	var next atomic.Int64
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				stopped := firstErr != nil
				mu.Unlock()
				if stopped {
					return
				}
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				if err := fn(i); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	return firstErr
}

// preprocessCues crops, pads, resizes, and optionally whitens cue frames in
// parallel while preserving input order.
func preprocessCues(
	cues []model.RenderedCue,
	opts ParseOptions,
	solidBgFallback bool,
	progress func(done, total int),
) ([]model.RenderedCue, error) {
	processed := make([]model.RenderedCue, len(cues))
	total := len(cues)
	var done atomic.Int64
	var progressMu sync.Mutex // progress callbacks are not required to be thread-safe
	err := parallelFor(total, func(i int) error {
		cue := cues[i]
		img := image.Image(cue.Frame)
		cropped := imageops.AutocropNonTransparent(img, solidBgFallback)
		padded, err := imageops.AddInnerPadding(cropped, opts.Padding)
		if err != nil {
			return err
		}
		resized, err := imageops.ResizeToMaxWidth(padded, opts.MaxWidth)
		if err != nil {
			return err
		}
		if opts.ForceWhite {
			resized = imageops.ForceWhiteForeground(resized)
		}

		processed[i] = model.RenderedCue{Cue: cue.Cue, Frame: toRGBA(resized)}
		if progress != nil {
			d := int(done.Add(1))
			progressMu.Lock()
			progress(d, total)
			progressMu.Unlock()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return processed, nil
}

func toRGBA(src image.Image) *image.RGBA {
	bounds := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Src)
	return dst
}

func writePNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return png.Encode(file, img)
}

func prepareOutputDir(outputDir string) error {
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	matches, _ := filepath.Glob(filepath.Join(outputDir, "sheet_*.png"))
	for _, match := range matches {
		_ = os.Remove(match)
	}
	_ = os.Remove(filepath.Join(outputDir, "timeline.srt"))
	_ = os.Remove(filepath.Join(outputDir, "mapping.json"))
	_ = os.RemoveAll(filepath.Join(outputDir, "temp"))
	return nil
}

func prepareExportOutputDir(outputDir string) error {
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	matches, _ := filepath.Glob(filepath.Join(outputDir, "cue_*.png"))
	for _, match := range matches {
		_ = os.Remove(match)
	}
	_ = os.Remove(filepath.Join(outputDir, "timeline.srt"))
	_ = os.Remove(filepath.Join(outputDir, "mapping.json"))
	return nil
}
