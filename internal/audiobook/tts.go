package audiobook

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	partChars      = 900
	charsPerSecond = 14.0
	MaxReference   = 30 * time.Second
)

type TTS struct {
	URL    string
	Model  string
	Client *http.Client
}

type request struct {
	Model    string `json:"model"`
	Input    string `json:"input"`
	Seed     int    `json:"seed"`
	NPredict int    `json:"n_predict"`
	Ref      string `json:"speaker_ref_b64,omitempty"`
	RefText  string `json:"speaker_ref_text,omitempty"`
}

func (t *TTS) Say(ctx context.Context, text string, seed, nPredict int, ref []byte, refText string) ([]byte, error) {
	body := request{Model: t.Model, Input: text, Seed: seed, NPredict: nPredict, RefText: refText}
	if len(ref) > 0 {
		body.Ref = base64.StdEncoding.EncodeToString(ref)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(t.URL, "/")+"/tts", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := t.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tts: %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	if _, err := Duration(data); err != nil {
		return nil, fmt.Errorf("tts: %w", err)
	}
	return data, nil
}

func (t *TTS) Voice(ctx context.Context, sample string, seed int) ([]byte, error) {
	return t.Say(ctx, sample, seed, 900, nil, "")
}

func split(segs []Segment) [][]Segment {
	var parts [][]Segment
	var cur []Segment
	size := 0
	for _, s := range segs {
		if len(cur) > 0 && size+len([]rune(s.Text)) > partChars {
			parts = append(parts, cur)
			cur, size = nil, 0
		}
		cur = append(cur, s)
		size += len([]rune(s.Text))
	}
	if len(cur) > 0 {
		parts = append(parts, cur)
	}
	return parts
}

const partPause = 400 * time.Millisecond

func (t *TTS) Chapter(ctx context.Context, segs []Segment, ref []byte, refText string, onPart func(part, parts int)) ([]byte, []time.Duration, error) {
	parts := split(segs)
	tags := Tags(refText)
	var audio [][]byte
	var took []time.Duration
	for n, part := range parts {
		if onPart != nil {
			onPart(n+1, len(parts))
		}
		var b strings.Builder
		chars := 0
		for i, s := range part {
			if i > 0 {
				b.WriteByte(' ')
			}
			tag := s.Tag
			if !tags[tag] {
				tag = 0
			}
			fmt.Fprintf(&b, "<|speaker:%d|>%s", tag, s.Text)
			chars += len([]rune(s.Text))
		}
		expect := time.Duration(float64(chars) / charsPerSecond * float64(time.Second))
		var data []byte
		for seed := 1; seed <= 3; seed++ {
			got, err := t.Say(ctx, b.String(), seed, 3000, ref, refText)
			if err != nil {
				return nil, nil, fmt.Errorf("part %d: %w", n+1, err)
			}
			data = got
			took, _ := Duration(got)
			if took >= expect/2 && took <= expect*2 {
				break
			}
			slog.Warn("voicing: a part came out the wrong length, again", "part", n+1, "took", took, "expected", expect, "seed", seed)
		}
		audio = append(audio, data)
		d, _ := Duration(data)
		took = append(took, d)
	}
	wav, err := Join(audio, partPause)
	return wav, took, err
}

type wavInfo struct {
	format []byte
	data   []byte
	rate   uint32
	block  uint16
}

func parseWAV(b []byte) (wavInfo, error) {
	var w wavInfo
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return w, errors.New("not a wav file")
	}
	for at := 12; at+8 <= len(b); {
		id, size := string(b[at:at+4]), int(binary.LittleEndian.Uint32(b[at+4:at+8]))
		body := at + 8
		end := body + size
		if size < 0 || end > len(b) || size == 0xFFFFFFFF {
			end = len(b)
		}
		switch id {
		case "fmt ":
			if end-body < 16 {
				return w, errors.New("short wav format")
			}
			w.format = b[body:end]
			w.rate = binary.LittleEndian.Uint32(b[body+4:])
			w.block = binary.LittleEndian.Uint16(b[body+12:])
		case "data":
			w.data = b[body:end]
		}
		at = end + end%2
	}
	if w.format == nil || w.data == nil || w.rate == 0 || w.block == 0 {
		return w, errors.New("wav without format or data")
	}
	return w, nil
}

func Duration(b []byte) (time.Duration, error) {
	w, err := parseWAV(b)
	if err != nil {
		return 0, err
	}
	frames := len(w.data) / int(w.block)
	return time.Duration(float64(frames) / float64(w.rate) * float64(time.Second)), nil
}

func Join(wavs [][]byte, pause time.Duration) ([]byte, error) {
	if len(wavs) == 0 {
		return nil, errors.New("nothing to join")
	}
	first, err := parseWAV(wavs[0])
	if err != nil {
		return nil, err
	}
	gap := make([]byte, int(float64(first.rate)*pause.Seconds())*int(first.block))
	var data bytes.Buffer
	for _, b := range wavs {
		w, err := parseWAV(b)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(w.format, first.format) {
			return nil, errors.New("wav parts differ in format")
		}
		data.Write(w.data)
		data.Write(gap)
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(4+8+len(first.format)+8+data.Len()))
	out.WriteString("WAVEfmt ")
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(first.format)))
	out.Write(first.format)
	out.WriteString("data")
	_ = binary.Write(&out, binary.LittleEndian, uint32(data.Len()))
	out.Write(data.Bytes())
	return out.Bytes(), nil
}

func Encode(ctx context.Context, wav []byte, path string) (string, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return path + ".wav", os.WriteFile(path+".wav", wav, 0o644)
	}
	out := path + ".opus"
	cmd := exec.CommandContext(ctx, ffmpeg, "-loglevel", "error", "-y", "-f", "wav", "-i", "pipe:0",
		"-c:a", "libopus", "-b:a", "40k", "-application", "voip", out+".tmp")
	cmd.Args = append(cmd.Args[:len(cmd.Args)-1], "-f", "ogg", out+".tmp")
	cmd.Stdin = bytes.NewReader(wav)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(out + ".tmp")
		return "", fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, os.Rename(out+".tmp", out)
}

func ToWAV(ctx context.Context, audio []byte) ([]byte, error) {
	if _, err := Duration(audio); err == nil {
		return audio, nil
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("only a wav file can be used without ffmpeg")
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-loglevel", "error", "-i", "pipe:0",
		"-ac", "1", "-ar", "24000", "-sample_fmt", "s16", "-f", "wav", "pipe:1")
	cmd.Stdin = bytes.NewReader(audio)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return fixStreamedSizes(out.Bytes()), nil
}

func fixStreamedSizes(b []byte) []byte {
	if len(b) < 12 || string(b[:4]) != "RIFF" {
		return b
	}
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(b)-8))
	for at := 12; at+8 <= len(b); {
		size := int(binary.LittleEndian.Uint32(b[at+4 : at+8]))
		if string(b[at:at+4]) == "data" {
			binary.LittleEndian.PutUint32(b[at+4:at+8], uint32(len(b)-at-8))
			break
		}
		at += 8 + size + size%2
	}
	return b
}
