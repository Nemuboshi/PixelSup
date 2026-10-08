package ocr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"pixelsup-go/internal/timeline"
)

// RunOCROnOutput runs OCR over the sheets described by mapping.json in
// outputDir and backfills timeline.srt with recognized text. When
// responseDumpDir is non-empty (PaddleOCR only), raw API responses are saved
// as one JSONL file per sheet.
func RunOCROnOutput(outputDir, configPath string, strict bool, responseDumpDir string, progressCB ProgressFunc) (string, error) {
	config, err := LoadOCRConfig(configPath)
	if err != nil {
		return "", err
	}
	provider, err := newProvider(config)
	if err != nil {
		return "", err
	}
	return runOCROnOutput(outputDir, config, provider, strict, responseDumpDir, progressCB)
}

// runOCROnOutput is the injectable core: tests pass a fake Provider instead of
// stubbing package-level function variables.
func runOCROnOutput(outputDir string, config OCRConfig, provider Provider, strict bool, responseDumpDir string, progressCB ProgressFunc) (string, error) {
	if responseDumpDir != "" {
		if config.Provider != ProviderPaddleOCR {
			return "", errors.New("--dump-paddle-responses requires ocr.provider: paddle_ocr")
		}
		if err := os.MkdirAll(responseDumpDir, 0o755); err != nil {
			return "", fmt.Errorf("create PaddleOCR response dump directory: %w", err)
		}
	}

	items, err := timeline.ReadMappingJSON(filepath.Join(outputDir, "mapping.json"))
	if err != nil {
		return "", err
	}

	bySheet := make(map[string][]timeline.MappingItem)
	for _, item := range items {
		bySheet[item.Sheet] = append(bySheet[item.Sheet], item)
	}
	for sheet := range bySheet {
		sort.Slice(bySheet[sheet], func(i, j int) bool {
			return bySheet[sheet][i].PositionInSheet < bySheet[sheet][j].PositionInSheet
		})
	}
	sheetNames := make([]string, 0, len(bySheet))
	for sheet := range bySheet {
		sheetNames = append(sheetNames, sheet)
	}
	sort.Strings(sheetNames)
	if progressCB != nil {
		progressCB(0, len(sheetNames), "")
	}

	type ocrJob struct {
		sheetName string
	}
	type ocrResult struct {
		sheetName string
		lines     []string
		err       error
		strictErr *ocrStrictSplitMismatchError
	}
	cueTexts := make(map[int]string, len(items))
	jobs := make(chan ocrJob)
	results := make(chan ocrResult, len(sheetNames))
	workerCount := config.MaxConcurrency
	if workerCount > len(sheetNames) {
		workerCount = len(sheetNames)
	}
	var workers sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for job := range jobs {
				sheetName := job.sheetName
				sheetPath := filepath.Join(outputDir, sheetName)
				if _, err := os.Stat(sheetPath); err != nil {
					if errors.Is(err, os.ErrNotExist) {
						results <- ocrResult{sheetName: sheetName, err: fmt.Errorf("sheet image missing: %s", sheetPath)}
						continue
					}
					results <- ocrResult{sheetName: sheetName, err: fmt.Errorf("stat sheet image %s: %w", sheetPath, err)}
					continue
				}
				sheetItems := bySheet[sheetName]
				expectedCount := len(sheetItems)
				dumpPath := ""
				if responseDumpDir != "" {
					base := strings.TrimSuffix(filepath.Base(sheetName), filepath.Ext(sheetName))
					dumpPath = filepath.Join(responseDumpDir, base+".jsonl")
					if err := os.WriteFile(dumpPath, nil, 0o644); err != nil {
						results <- ocrResult{sheetName: sheetName, err: fmt.Errorf("create PaddleOCR response dump: %w", err)}
						continue
					}
				}

				if strict {
					lines, strictErr := strictSheetLines(provider, sheetPath, expectedCount, dumpPath)
					if strictErr != nil {
						var mismatchErr *ocrStrictSplitMismatchError
						if errors.As(strictErr, &mismatchErr) {
							results <- ocrResult{
								sheetName: sheetName,
								lines:     alignLineCount(mismatchErr.LastLines, expectedCount),
								strictErr: mismatchErr,
							}
							continue
						}
						results <- ocrResult{sheetName: sheetName, err: strictErr}
						continue
					}
					results <- ocrResult{sheetName: sheetName, lines: lines}
					continue
				}
				text, textErr := provider.SheetText(sheetPath, expectedCount, dumpPath)
				if textErr != nil {
					results <- ocrResult{sheetName: sheetName, err: textErr}
					continue
				}
				results <- ocrResult{
					sheetName: sheetName,
					lines:     splitLinesByDigitSeparator(text, expectedCount),
				}
			}
		}()
	}

	go func() {
		for _, sheetName := range sheetNames {
			jobs <- ocrJob{sheetName: sheetName}
		}
		close(jobs)
		workers.Wait()
		close(results)
	}()

	strictMismatchErrors := make([]*ocrStrictSplitMismatchError, 0)
	for completed := 0; completed < len(sheetNames); completed++ {
		result, ok := <-results
		if !ok {
			return "", errors.New("OCR worker pool closed unexpectedly")
		}
		if result.err != nil {
			return "", result.err
		}
		for i, item := range bySheet[result.sheetName] {
			if i >= len(result.lines) {
				break
			}
			cueTexts[item.CueIndex] = strings.TrimSpace(result.lines[i])
		}
		if result.strictErr != nil {
			strictMismatchErrors = append(strictMismatchErrors, result.strictErr)
		}
		if progressCB != nil {
			progressCB(completed+1, len(sheetNames), result.sheetName)
		}
	}

	outPath := filepath.Join(outputDir, "timeline.srt")
	if err := timeline.WriteOCRSRT(items, cueTexts, outPath); err != nil {
		return "", fmt.Errorf("write OCR timeline %s: %w", outPath, err)
	}
	if len(strictMismatchErrors) > 0 {
		parts := make([]string, 0, len(strictMismatchErrors))
		for _, e := range strictMismatchErrors {
			parts = append(parts, "- "+e.Error())
		}
		return outPath, fmt.Errorf("strict OCR mismatches:\n%s", strings.Join(parts, "\n"))
	}
	return outPath, nil
}
