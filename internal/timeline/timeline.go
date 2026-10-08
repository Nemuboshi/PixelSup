package timeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"pixelsup-go/internal/model"
)

// MappingItem is the serialized per-cue shape used by mapping.json. It is the
// single schema shared by the pipeline writers and the OCR reader.
type MappingItem struct {
	CueIndex        int    `json:"cue_index"`
	StartMS         int    `json:"start_ms"`
	EndMS           int    `json:"end_ms"`
	Sheet           string `json:"sheet"`
	PositionInSheet int    `json:"position_in_sheet"`
}

// mappingPayload is the root structure for mapping.json output.
type mappingPayload struct {
	Items []MappingItem `json:"items"`
}

// FormatSRTTimestamp converts millisecond time to SRT timestamp format.
// It follows HH:MM:SS,mmm and clamps negative values to 0.
func FormatSRTTimestamp(ms int) string {
	if ms < 0 {
		ms = 0
	}

	hh := ms / 3_600_000
	ms %= 3_600_000
	mm := ms / 60_000
	ms %= 60_000
	ss := ms / 1_000
	ms %= 1_000

	return fmt.Sprintf("%02d:%02d:%02d,%03d", hh, mm, ss, ms)
}

// ImageMarker renders the [img:sheet#pos] placeholder used for cues without text.
func ImageMarker(item MappingItem) string {
	return fmt.Sprintf("[img:%s#%02d]", item.Sheet, item.PositionInSheet)
}

// WriteSRT writes timeline.srt with image marker text, mirroring current Python behavior.
// It fails fast if any cue index has no placement mapping.
func WriteSRT(cues []model.SubtitleCue, placements map[int]model.CuePlacement, outPath string) error {
	items, err := mappingItems(cues, placements)
	if err != nil {
		return err
	}
	return writeSRT(items, ImageMarker, outPath)
}

// WriteOCRSRT writes timeline.srt with OCR-backfilled cue text sorted by cue
// index, falling back to the image marker when a cue has no text.
func WriteOCRSRT(items []MappingItem, cueTexts map[int]string, outPath string) error {
	sorted := append([]MappingItem(nil), items...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].CueIndex < sorted[j].CueIndex })
	return writeSRT(sorted, func(item MappingItem) string {
		if text := strings.TrimSpace(cueTexts[item.CueIndex]); text != "" {
			return text
		}
		return ImageMarker(item)
	}, outPath)
}

// writeSRT is the shared SRT assembler: one block per item, numbered in order.
func writeSRT(items []MappingItem, textOf func(MappingItem) string, outPath string) error {
	lines := make([]string, 0, len(items)*4)
	for i, item := range items {
		lines = append(lines, strconv.Itoa(i+1))
		lines = append(lines, fmt.Sprintf("%s --> %s", FormatSRTTimestamp(item.StartMS), FormatSRTTimestamp(item.EndMS)))
		lines = append(lines, textOf(item))
		lines = append(lines, "")
	}

	content := []byte(joinLines(lines))
	return os.WriteFile(outPath, content, 0o644)
}

// WriteMappingJSON writes mapping.json used by downstream OCR and tooling.
// The function preserves cue order as provided by the caller.
func WriteMappingJSON(cues []model.SubtitleCue, placements map[int]model.CuePlacement, outPath string) error {
	items, err := mappingItems(cues, placements)
	if err != nil {
		return err
	}

	payload := mappingPayload{Items: items}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal mapping.json: %w", err)
	}
	return os.WriteFile(outPath, b, 0o644)
}

// ReadMappingJSON loads the mapping.json produced by WriteMappingJSON.
func ReadMappingJSON(path string) ([]MappingItem, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("mapping.json not found in %s", filepath.Dir(path))
		}
		return nil, fmt.Errorf("stat mapping.json: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read mapping.json: %w", err)
	}
	var payload mappingPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse mapping.json: %w", err)
	}
	if len(payload.Items) == 0 {
		return nil, errors.New("mapping.json contains no items")
	}
	return payload.Items, nil
}

func mappingItems(cues []model.SubtitleCue, placements map[int]model.CuePlacement) ([]MappingItem, error) {
	items := make([]MappingItem, 0, len(cues))
	for _, cue := range cues {
		placement, ok := placements[cue.Index]
		if !ok {
			return nil, fmt.Errorf("missing placement for cue index %d", cue.Index)
		}
		items = append(items, MappingItem{
			CueIndex:        cue.Index,
			StartMS:         cue.StartMS,
			EndMS:           cue.EndMS,
			Sheet:           placement.SheetName,
			PositionInSheet: placement.PositionInSheet,
		})
	}
	return items, nil
}

// joinLines is intentionally tiny and allocation-friendly for deterministic output.
func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	n := 0
	for _, line := range lines {
		n += len(line) + 1
	}
	buf := make([]byte, 0, n)
	for i, line := range lines {
		buf = append(buf, line...)
		if i < len(lines)-1 {
			buf = append(buf, '\n')
		}
	}
	return string(buf)
}
