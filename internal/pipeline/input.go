package pipeline

import (
	"errors"
	"fmt"
	"image"
	"iter"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"pixelsup-go/internal/model"
	"pixelsup-go/internal/parser/idxsub"
	"pixelsup-go/internal/parser/sup"
)

// inputKind identifies the decoded source format.
type inputKind int

const (
	inputKindSUP inputKind = iota
	inputKindIDX
	inputKindImageDir
)

// cueStream yields rendered cues one at a time so the pipeline can process and
// release frames incrementally instead of holding the whole input in memory.
type cueStream struct {
	kind inputKind
	// count is the expected cue count, or -1 when unknown upfront (SUP).
	count int
	cues  iter.Seq2[model.RenderedCue, error]
}

func openCueStream(input string, info os.FileInfo) (cueStream, error) {
	if info.IsDir() {
		return openImageDirStream(input)
	}

	ext := strings.ToLower(filepath.Ext(input))
	raw, err := os.ReadFile(input)
	if err != nil {
		return cueStream{}, fmt.Errorf("read input file: %w", err)
	}

	switch ext {
	case ".sup":
		return cueStream{kind: inputKindSUP, count: -1, cues: sup.IterateCues(raw)}, nil
	case ".idx":
		idxText := string(raw)
		subPath := strings.TrimSuffix(input, filepath.Ext(input)) + ".sub"
		subData, err := os.ReadFile(subPath)
		if err != nil {
			return cueStream{}, fmt.Errorf("read matching .sub file: %w", err)
		}
		_, entries := idxsub.ParseIDX(idxText)
		return cueStream{kind: inputKindIDX, count: len(entries), cues: idxsub.IterateCues(idxText, subData)}, nil
	default:
		return cueStream{}, errors.New("input file must be .sup or .idx, or provide a directory of numbered images")
	}
}

func openImageDirStream(inputDir string) (cueStream, error) {
	entries, err := os.ReadDir(inputDir)
	if err != nil {
		return cueStream{}, err
	}
	type pair struct {
		n int
		p string
	}
	numbered := make([]pair, 0)
	suffix := ""
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
			continue
		}
		if suffix == "" {
			suffix = ext
		} else if suffix != ext {
			return cueStream{}, errors.New("image directory must use a single format only (all .png or all .jpg)")
		}
		stem := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		n, err := strconv.Atoi(stem)
		if err != nil {
			return cueStream{}, fmt.Errorf("image filename must be numeric: %s", entry.Name())
		}
		numbered = append(numbered, pair{n: n, p: filepath.Join(inputDir, entry.Name())})
	}
	if len(numbered) == 0 {
		return cueStream{}, errors.New("no .png/.jpg files found in directory")
	}
	sort.Slice(numbered, func(i, j int) bool { return numbered[i].n < numbered[j].n })
	for i := 1; i < len(numbered); i++ {
		if numbered[i].n == numbered[i-1].n {
			return cueStream{}, fmt.Errorf("duplicate image number: %d", numbered[i].n)
		}
	}
	expected := numbered[0].n
	for _, item := range numbered {
		if item.n != expected {
			return cueStream{}, fmt.Errorf("image numbers must be consecutive; missing number: %d", expected)
		}
		expected++
	}

	stream := cueStream{kind: inputKindImageDir, count: len(numbered)}
	stream.cues = func(yield func(model.RenderedCue, error) bool) {
		for i, item := range numbered {
			file, err := os.Open(item.p)
			if err != nil {
				yield(model.RenderedCue{}, err)
				return
			}
			img, _, err := image.Decode(file)
			_ = file.Close()
			if err != nil {
				yield(model.RenderedCue{}, fmt.Errorf("decode image %s: %w", item.p, err))
				return
			}
			if !yield(model.RenderedCue{
				Cue: model.SubtitleCue{
					Index:   item.n,
					StartMS: i * 1000,
					EndMS:   (i + 1) * 1000,
				},
				Frame: toRGBA(img),
			}, nil) {
				return
			}
		}
	}
	return stream, nil
}
