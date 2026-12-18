package provider

import (
	"bytes"
	"context"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestStubOutputsValidPayloads(t *testing.T) {
	s := NewStub()

	img, err := s.GenerateImage(context.Background(), ImageRequest{Prompt: "test", AspectRatio: "4:5"})
	if err != nil {
		t.Fatalf("GenerateImage: %v", err)
	}
	if img.MIMEType != "image/png" || detectMIME(img.Data) != "image/png" || img.Extension != ".png" || img.CostHint != "stub:free" {
		t.Fatalf("invalid stub PNG metadata: %+v", img)
	}
	decoded, err := png.Decode(bytes.NewReader(img.Data))
	if err != nil || decoded.Bounds().Dx() != 1 || decoded.Bounds().Dy() != 1 {
		t.Fatalf("stub PNG failed png.Decode: err=%v bounds=%v", err, decoded)
	}

	vid, err := s.GenerateVideo(context.Background(), VideoRequest{Prompt: "test", DurationSeconds: 4})
	if err != nil {
		t.Fatalf("GenerateVideo: %v", err)
	}
	if vid.MIMEType != "video/mp4" || detectMIME(vid.Data) != "video/mp4" || vid.Extension != ".mp4" || vid.DurationMS != 4000 {
		t.Fatalf("invalid stub MP4: %+v", vid)
	}
	if !bytes.Contains(vid.Data, []byte("moov")) || !bytes.Contains(vid.Data, []byte("mdat")) {
		t.Fatalf("stub MP4 missing moov/mdat boxes")
	}

	aud, err := s.GenerateAudio(context.Background(), AudioRequest{Text: "Hallo", DurationSeconds: 1})
	if err != nil {
		t.Fatalf("GenerateAudio: %v", err)
	}
	if aud.MIMEType != "audio/wav" || detectMIME(aud.Data) != "audio/wav" || aud.Extension != ".wav" || aud.Transcript != "Hallo" {
		t.Fatalf("invalid stub WAV: %+v", aud)
	}
	if len(aud.Data) <= 44 || string(aud.Data[0:4]) != "RIFF" || string(aud.Data[8:12]) != "WAVE" {
		t.Fatalf("stub WAV header invalid")
	}
	riffSize := int(binary.LittleEndian.Uint32(aud.Data[4:8]))
	if riffSize != len(aud.Data)-8 {
		t.Fatalf("stub WAV RIFF size mismatch: got %d want %d", riffSize, len(aud.Data)-8)
	}

	voices, err := s.ListVoices(context.Background())
	if err != nil || len(voices) == 0 {
		t.Fatalf("ListVoices failed: %v %+v", err, voices)
	}
}
