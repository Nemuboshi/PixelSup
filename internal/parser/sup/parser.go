package sup

import (
	"fmt"
	"image"
	"image/draw"
	"iter"

	"pixelsup-go/internal/model"
)

const (
	segmentPDS = 0x14
	segmentODS = 0x15
	segmentPCS = 0x16
	segmentEND = 0x80
)

type paletteEntry struct {
	y     uint8
	cb    uint8
	cr    uint8
	alpha uint8
}

type objectDefinition struct {
	width   int
	height  int
	rleData []byte
}

type cropRect struct {
	x int
	y int
	w int
	h int
}

type compositionObject struct {
	objectID int
	x        int
	y        int
	crop     *cropRect
}

type displaySetState struct {
	hasPTS             bool
	pts90k             int
	paletteID          int
	compositionObjects []compositionObject
}

type objectAssembly struct {
	width          int
	height         int
	expectedRLELen int
	buf            []byte
}

type frameAtPTS struct {
	pts90k int
	frame  *image.RGBA
}

// ParseCuesAndFrames parses raw SUP bytes and returns fully rendered subtitle cues.
//
// Supported display-set behavior mirrors the Python reference pipeline:
//   - PCS updates the active display state (timing, palette id, object placements).
//   - PDS updates palette entries by palette id.
//   - ODS assembles RLE object payloads (including multi-segment objects).
//   - END finalizes one display set into one RGBA frame, or clears the screen
//     when the display set carries no composition objects.
//
// Timing conversion follows PGS 90kHz ticks -> milliseconds by truncation,
// matching the millisecond values other SRT tooling produces for the same
// source.
func ParseCuesAndFrames(data []byte) ([]model.RenderedCue, error) {
	rendered := make([]model.RenderedCue, 0)
	for cue, err := range IterateCues(data) {
		if err != nil {
			return nil, err
		}
		rendered = append(rendered, cue)
	}
	return rendered, nil
}

// IterateCues is the streaming form of ParseCuesAndFrames: frames are rendered
// and yielded one display set at a time so callers can release each frame
// before the next is decoded. A cue ends at the display set that clears the
// screen, so iteration keeps a one-cue lookahead.
func IterateCues(data []byte) iter.Seq2[model.RenderedCue, error] {
	return func(yield func(model.RenderedCue, error) bool) {
		segments, err := ParseSegments(data)
		if err != nil {
			yield(model.RenderedCue{}, err)
			return
		}

		palettes := make(map[int]map[uint8]paletteEntry)
		objects := make(map[int]objectDefinition)
		assemblies := make(map[int]objectAssembly)
		state := displaySetState{}

		index := 0
		var pending *frameAtPTS
		emit := func(f frameAtPTS, endMS int) bool {
			index++
			startMS := ptsToMS(f.pts90k)
			if endMS <= startMS {
				// Keep cues visible when timestamps are duplicated or out-of-order.
				endMS = startMS + 500
			}
			return yield(model.RenderedCue{
				Cue: model.SubtitleCue{
					Index:   index,
					StartMS: startMS,
					EndMS:   endMS,
				},
				Frame: f.frame,
			}, nil)
		}

		for idx, seg := range segments {
			switch seg.Type {
			case segmentPCS:
				nextState, pcsErr := parsePCS(seg.Body, seg.PTS90K)
				if pcsErr != nil {
					yield(model.RenderedCue{}, fmt.Errorf("PCS parse failed at segment %d: %w", idx, pcsErr))
					return
				}
				state = nextState

			case segmentPDS:
				if pdsErr := parsePDS(seg.Body, palettes); pdsErr != nil {
					yield(model.RenderedCue{}, fmt.Errorf("PDS parse failed at segment %d: %w", idx, pdsErr))
					return
				}

			case segmentODS:
				if odsErr := parseODS(seg.Body, objects, assemblies); odsErr != nil {
					yield(model.RenderedCue{}, fmt.Errorf("ODS parse failed at segment %d: %w", idx, odsErr))
					return
				}

			case segmentEND:
				// An empty display set clears the screen: the picture disappears at
				// this PTS, so it ends the pending cue. Ending cues at the next cue's
				// start instead would stretch each line across the silent gap after it.
				if len(state.compositionObjects) == 0 {
					if pending != nil {
						if !emit(*pending, ptsToMS(state.pts90k)) {
							return
						}
						pending = nil
					}
					state = displaySetState{}
					continue
				}
				if frame, ok := finalizeDisplaySet(state, palettes, objects); ok {
					current := frameAtPTS{pts90k: state.pts90k, frame: frame}
					// A cue still pending here means the source never emitted a clear
					// set, so keep the back-to-back fallback instead of dropping it.
					if pending != nil {
						if !emit(*pending, ptsToMS(current.pts90k)) {
							return
						}
					}
					pending = &current
				}
				// END starts a fresh display set. Persistent palette/object stores are kept.
				state = displaySetState{}
			}
		}

		// A trailing cue with no clear display set stays on screen for a fixed tail.
		if pending != nil {
			emit(*pending, ptsToMS(pending.pts90k)+2_000)
		}
	}
}

// ptsToMS converts a PGS 90kHz timestamp to milliseconds by truncation. Other
// SRT tooling truncates too, so rounding would shift every cue by 1ms and stop
// this output from lining up with existing subtitles for the same source.
func ptsToMS(pts90k int) int {
	if pts90k < 0 {
		return 0
	}
	return pts90k / 90
}

func parsePCS(body []byte, pts90k int) (displaySetState, error) {
	if len(body) < 11 {
		return displaySetState{}, fmt.Errorf("PCS body too short: %d", len(body))
	}

	paletteID := int(body[9])
	count := int(body[10])
	objs := make([]compositionObject, 0, count)
	pos := 11

	for i := 0; i < count; i++ {
		if pos+8 > len(body) {
			break
		}

		obj := compositionObject{
			objectID: u16(body, pos),
			x:        u16(body, pos+4),
			y:        u16(body, pos+6),
		}
		cropFlag := body[pos+3]&0x40 != 0
		pos += 8

		if cropFlag {
			if pos+8 > len(body) {
				break
			}
			obj.crop = &cropRect{
				x: u16(body, pos),
				y: u16(body, pos+2),
				w: u16(body, pos+4),
				h: u16(body, pos+6),
			}
			pos += 8
		}

		objs = append(objs, obj)
	}

	return displaySetState{
		hasPTS:             true,
		pts90k:             pts90k,
		paletteID:          paletteID,
		compositionObjects: objs,
	}, nil
}

func parsePDS(body []byte, palettes map[int]map[uint8]paletteEntry) error {
	if len(body) < 2 {
		return fmt.Errorf("PDS body too short: %d", len(body))
	}

	paletteID := int(body[0])
	entries := make(map[uint8]paletteEntry)
	for pos := 2; pos+5 <= len(body); pos += 5 {
		idx := body[pos]
		entries[idx] = paletteEntry{
			y:     body[pos+1],
			cr:    body[pos+2],
			cb:    body[pos+3],
			alpha: body[pos+4],
		}
	}
	palettes[paletteID] = entries
	return nil
}

func parseODS(body []byte, objects map[int]objectDefinition, assemblies map[int]objectAssembly) error {
	if len(body) < 4 {
		return fmt.Errorf("ODS body too short: %d", len(body))
	}

	objID := u16(body, 0)
	sequenceFlag := body[3]
	first := sequenceFlag == 0x80 || sequenceFlag == 0xC0
	last := sequenceFlag == 0x40 || sequenceFlag == 0xC0
	pos := 4

	if first {
		if pos+7 > len(body) {
			return fmt.Errorf("ODS first-segment body too short: %d", len(body))
		}

		objectDataLength := u24(body, pos)
		width := u16(body, pos+3)
		height := u16(body, pos+5)
		pos += 7

		expectedRLELen := objectDataLength
		if objectDataLength >= 4 {
			// Some sources count width/height bytes in object_data_length; others do not.
			expectedRLELen = objectDataLength - 4
		}

		chunk := make([]byte, len(body[pos:]))
		copy(chunk, body[pos:])
		assemblies[objID] = objectAssembly{
			width:          width,
			height:         height,
			expectedRLELen: expectedRLELen,
			buf:            chunk,
		}

		if last {
			materializeObject(objID, objects, assemblies)
		}
		return nil
	}

	current, ok := assemblies[objID]
	if !ok {
		return nil
	}

	current.buf = append(current.buf, body[pos:]...)
	assemblies[objID] = current
	if last {
		materializeObject(objID, objects, assemblies)
	}

	return nil
}

func materializeObject(objID int, objects map[int]objectDefinition, assemblies map[int]objectAssembly) {
	assembled, ok := assemblies[objID]
	if !ok {
		return
	}

	rle := assembled.buf
	if len(rle) > assembled.expectedRLELen {
		rle = rle[:assembled.expectedRLELen]
	}
	stableCopy := make([]byte, len(rle))
	copy(stableCopy, rle)

	objects[objID] = objectDefinition{
		width:   assembled.width,
		height:  assembled.height,
		rleData: stableCopy,
	}
	delete(assemblies, objID)
}

func finalizeDisplaySet(
	state displaySetState,
	palettes map[int]map[uint8]paletteEntry,
	objects map[int]objectDefinition,
) (*image.RGBA, bool) {
	if !state.hasPTS || len(state.compositionObjects) == 0 {
		return nil, false
	}

	palette := palettes[state.paletteID]
	minX := state.compositionObjects[0].x
	minY := state.compositionObjects[0].y
	maxX := minX
	maxY := minY

	type renderedObject struct {
		x      int
		y      int
		sprite *image.RGBA
	}
	rendered := make([]renderedObject, 0, len(state.compositionObjects))

	for _, obj := range state.compositionObjects {
		if obj.x < minX {
			minX = obj.x
		}
		if obj.y < minY {
			minY = obj.y
		}

		defn, ok := objects[obj.objectID]
		if !ok {
			continue
		}

		sprite := renderObject(defn, palette)
		if obj.crop != nil {
			sprite = cropRGBA(sprite, *obj.crop)
		}

		rendered = append(rendered, renderedObject{x: obj.x, y: obj.y, sprite: sprite})

		if right := obj.x + sprite.Bounds().Dx(); right > maxX {
			maxX = right
		}
		if bottom := obj.y + sprite.Bounds().Dy(); bottom > maxY {
			maxY = bottom
		}
	}

	if len(rendered) == 0 {
		return nil, false
	}

	canvas := image.NewRGBA(image.Rect(0, 0, maxX-minX, maxY-minY))
	for _, item := range rendered {
		dst := image.Rect(
			item.x-minX,
			item.y-minY,
			item.x-minX+item.sprite.Bounds().Dx(),
			item.y-minY+item.sprite.Bounds().Dy(),
		)
		draw.Draw(canvas, dst, item.sprite, image.Point{}, draw.Over)
	}

	return canvas, true
}

func renderObject(defn objectDefinition, palette map[uint8]paletteEntry) *image.RGBA {
	indices := DecodeRLEIndices(defn.rleData, defn.width, defn.height)
	rgba := image.NewRGBA(image.Rect(0, 0, defn.width, defn.height))

	// Build a fixed-size index->RGBA lookup table once, then render by direct
	// slice indexing to avoid per-pixel map lookups and PixOffset math.
	var lut [256][4]byte
	for idx, entry := range palette {
		r, g, b, a := ycbcrToRGBA(int(entry.y), int(entry.cb), int(entry.cr), int(entry.alpha))
		lut[idx] = [4]byte{byte(r), byte(g), byte(b), byte(a)}
	}

	pix := rgba.Pix
	for i, idx := range indices {
		off := i * 4
		c := lut[idx]
		pix[off+0] = c[0]
		pix[off+1] = c[1]
		pix[off+2] = c[2]
		pix[off+3] = c[3]
	}

	return rgba
}

func cropRGBA(src *image.RGBA, crop cropRect) *image.RGBA {
	if crop.w <= 0 || crop.h <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}

	dst := image.NewRGBA(image.Rect(0, 0, crop.w, crop.h))
	// draw.Draw handles out-of-bounds source areas by keeping destination pixels transparent.
	draw.Draw(dst, dst.Bounds(), src, image.Point{X: crop.x, Y: crop.y}, draw.Src)
	return dst
}
