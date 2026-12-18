package provider

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"sync"
)

var (
	stubPNGOnce sync.Once
	stubPNGData []byte
	stubMP4Data = buildMinimalMP4()
)

// Stub is an offline provider returning real minimal valid binary payloads
// (1x1 PNG, minimal ftypisom MP4, valid 44-byte RIFF/WAVE PCM) with zero
// network calls.
type Stub struct{}

// NewStub creates a deterministic offline stub provider.
func NewStub() *Stub {
	return &Stub{}
}

func (s *Stub) ID() string          { return "stub" }
func (s *Stub) DisplayName() string { return "Offline Stub" }

func (s *Stub) Capabilities() Capabilities {
	return Capabilities{
		ID:          s.ID(),
		DisplayName: s.DisplayName(),
		Kinds:       []string{KindImage, KindVideo, KindAudio},
		Models: map[string][]string{
			KindImage: {"stub-image-v1"},
			KindVideo: {"stub-video-v1"},
			KindAudio: {"stub-audio-v1"},
		},
		AspectRatios:         []string{"1:1", "4:5", "5:4", "16:9", "9:16", "4:3", "3:4"},
		MaxDurationSeconds:   30,
		SupportsImageToVideo: true,
		SupportsVoices:       true,
		AllowPrivate:         false,
	}
}

func (s *Stub) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	model := req.Model
	if model == "" {
		model = "stub-image-v1"
	}
	stubPNGOnce.Do(func() {
		img := image.NewRGBA(image.Rect(0, 0, 1, 1))
		img.SetRGBA(0, 0, color.RGBA{R: 0x3b, G: 0x82, B: 0xf6, A: 0xff})
		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		stubPNGData = buf.Bytes()
	})
	data := make([]byte, len(stubPNGData))
	copy(data, stubPNGData)
	w, h := aspectRatioToDimensions(req.AspectRatio, req.Width, req.Height)
	out := Output{
		Kind:      KindImage,
		Data:      data,
		MIMEType:  "image/png",
		Width:     w,
		Height:    h,
		Provider:  s.ID(),
		Model:     model,
		CostHint:  "stub:free",
		Extension: ".png",
	}
	enrichOutput(&out)
	return out, nil
}

func (s *Stub) GenerateVideo(ctx context.Context, req VideoRequest) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	model := req.Model
	if model == "" {
		model = "stub-video-v1"
	}
	duration := req.DurationSeconds
	if duration <= 0 {
		duration = 5
	}
	data := make([]byte, len(stubMP4Data))
	copy(data, stubMP4Data)
	out := Output{
		Kind:       KindVideo,
		Data:       data,
		MIMEType:   "video/mp4",
		Width:      1280,
		Height:     720,
		DurationMS: int64(duration) * 1000,
		Provider:   s.ID(),
		Model:      model,
		CostHint:   "stub:free",
		Extension:  ".mp4",
	}
	enrichOutput(&out)
	return out, nil
}

func (s *Stub) GenerateAudio(ctx context.Context, req AudioRequest) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	model := req.Model
	if model == "" {
		model = "stub-audio-v1"
	}
	durationMS := int64(req.DurationSeconds) * 1000
	if durationMS <= 0 {
		durationMS = 250
	}
	// Keep stub payload compact (max 1s of 16kHz mono 16-bit PCM).
	samples := int(durationMS * 16)
	if samples > 16000 {
		samples = 16000
	}
	if samples < 160 {
		samples = 160
	}
	data := buildMinimalWAV(16000, 1, 16, samples)
	transcript := req.Text
	if transcript == "" {
		transcript = req.Prompt
	}
	out := Output{
		Kind:       KindAudio,
		Data:       data,
		MIMEType:   "audio/wav",
		DurationMS: durationMS,
		Provider:   s.ID(),
		Model:      model,
		CostHint:   "stub:free",
		Transcript: transcript,
		Extension:  ".wav",
	}
	enrichOutput(&out)
	return out, nil
}

func (s *Stub) ListVoices(ctx context.Context) ([]Voice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []Voice{
		{ID: "stub-de-female", Name: "Stub Anna (DE)", Language: "de", Labels: map[string]string{"gender": "female", "language": "de"}},
		{ID: "stub-de-male", Name: "Stub Lukas (DE)", Language: "de", Labels: map[string]string{"gender": "male", "language": "de"}},
		{ID: "stub-en-neutral", Name: "Stub Alex (EN)", Language: "en", Labels: map[string]string{"gender": "neutral", "language": "en"}},
	}, nil
}

// buildMinimalMP4 constructs a compact, structurally valid ftypisom + moov(mvhd) + mdat skeleton.
func buildMinimalMP4() []byte {
	ftypPayload := []byte{
		'i', 's', 'o', 'm', // major brand
		0x00, 0x00, 0x02, 0x00, // minor version
		'i', 's', 'o', 'm', // compatible brand
		'i', 's', 'o', '2',
		'm', 'p', '4', '1',
	}
	ftyp := mp4Box("ftyp", ftypPayload)

	// Minimal version-0 mvhd box (108 bytes total including 8-byte header).
	mvhdPayload := make([]byte, 100)
	// timescale = 1000
	binary.BigEndian.PutUint32(mvhdPayload[12:16], 1000)
	// duration = 1000 (1s)
	binary.BigEndian.PutUint32(mvhdPayload[16:20], 1000)
	// rate = 1.0 (0x00010000)
	binary.BigEndian.PutUint32(mvhdPayload[20:24], 0x00010000)
	// volume = 1.0 (0x0100)
	binary.BigEndian.PutUint16(mvhdPayload[24:26], 0x0100)
	// unity matrix
	binary.BigEndian.PutUint32(mvhdPayload[36:40], 0x00010000)
	binary.BigEndian.PutUint32(mvhdPayload[52:56], 0x00010000)
	binary.BigEndian.PutUint32(mvhdPayload[68:72], 0x40000000)
	// next_track_ID = 1
	binary.BigEndian.PutUint32(mvhdPayload[96:100], 1)

	moov := mp4Box("moov", mp4Box("mvhd", mvhdPayload))
	mdat := mp4Box("mdat", []byte{0, 0, 0, 0})

	var buf bytes.Buffer
	buf.Write(ftyp)
	buf.Write(moov)
	buf.Write(mdat)
	return buf.Bytes()
}

func mp4Box(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType)
	copy(out[8:], payload)
	return out
}

// buildMinimalWAV writes a valid 44-byte RIFF/WAVE PCM header followed by
// silent samples.
func buildMinimalWAV(sampleRate, numChannels, bitsPerSample, numSamples int) []byte {
	byteRate := sampleRate * numChannels * bitsPerSample / 8
	blockAlign := numChannels * bitsPerSample / 8
	dataSize := numSamples * blockAlign
	out := make([]byte, 44+dataSize)

	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+dataSize))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16) // PCM fmt chunk size
	binary.LittleEndian.PutUint16(out[20:22], 1)  // PCM format
	binary.LittleEndian.PutUint16(out[22:24], uint16(numChannels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(out[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(out[34:36], uint16(bitsPerSample))
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(dataSize))
	return out
}
