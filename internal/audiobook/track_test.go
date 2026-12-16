package audiobook

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func pcmWAV(rate int, pieces ...float64) []byte {
	var data bytes.Buffer
	loud := true
	for _, sec := range pieces {
		for i := 0; i < int(sec*float64(rate)); i++ {
			v := int16(0)
			if loud {
				v = 8000
				if i%2 == 1 {
					v = -8000
				}
			}
			_ = binary.Write(&data, binary.LittleEndian, v)
		}
		loud = !loud
	}
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+data.Len()))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(data.Len()))
	b.Write(data.Bytes())
	return b.Bytes()
}

func TestATrackKeepsEachSentenceInsideItsPart(t *testing.T) {
	long := strings.Repeat("Слово за словом идёт речь. ", 25)
	segs := []Segment{{Text: "Глава 1"}, {Text: long, Para: 1}, {Text: long, Para: 2}}
	parts := split(segs)
	if len(parts) != 2 {
		t.Fatalf("%d parts", len(parts))
	}
	track, err := BuildTrack(pcmWAV(1000, 10, 0.4, 12, 0.4), segs, []time.Duration{10 * time.Second, 12 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if track.Duration != 22.8 || len(track.Peaks) == 0 {
		t.Fatalf("duration %v, %d peaks", track.Duration, len(track.Peaks))
	}
	firstOfSecond := 1 + strings.Count(long, ".")
	for i, c := range track.Cues {
		if c.End < c.Start || (i > 0 && c.Start < track.Cues[i-1].End) {
			t.Fatalf("cue %d %+v overlaps or runs backwards", i, c)
		}
		if i < firstOfSecond && c.End > 10 || i >= firstOfSecond && c.Start < 10.4 {
			t.Errorf("cue %d %+v is outside its part", i, c)
		}
	}
	if !track.Cues[0].Head || track.Cues[1].Para != 1 || track.Cues[len(track.Cues)-1].Para != 2 {
		t.Errorf("paragraphs: %+v %+v", track.Cues[0], track.Cues[1])
	}
}

func TestASentenceBoundarySnapsToThePause(t *testing.T) {
	segs := []Segment{{Text: "Первая фраза тут. Вторая фраза тут."}}
	track, err := BuildTrack(pcmWAV(1000, 4, 0.5, 6), segs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(track.Cues) != 2 || track.Cues[0].End != 4 || track.Cues[1].Start != 4.5 || track.Cues[1].End != 10.5 {
		t.Errorf("cues %+v", track.Cues)
	}
	if !track.Cues[0].Head || track.Cues[0].Para != 0 {
		t.Errorf("an old file without paragraphs: %+v", track.Cues[0])
	}
}
