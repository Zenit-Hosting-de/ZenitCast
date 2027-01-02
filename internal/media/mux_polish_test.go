package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
)

var (
	reMeanVolume = regexp.MustCompile(`mean_volume:\s*([-+]?\d+(?:\.\d+)?)\s*dB`)
	reMaxVolume  = regexp.MustCompile(`max_volume:\s*([-+]?\d+(?:\.\d+)?)\s*dB`)
)

func probeVolumeDetect(t *testing.T, ffmpegBin, path string) (meanDB, maxDB float64) {
	t.Helper()
	out, err := exec.Command(ffmpegBin,
		"-hide_banner", "-nostats",
		"-i", path,
		"-af", "volumedetect",
		"-f", "null", "-",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg volumedetect failed: %v (%s)", err, out)
	}
	text := string(out)
	mMean := reMeanVolume.FindStringSubmatch(text)
	mMax := reMaxVolume.FindStringSubmatch(text)
	if mMean == nil || mMax == nil {
		t.Fatalf("volumedetect missing mean/max volume in output:\n%s", text)
	}
	meanDB, err = strconv.ParseFloat(mMean[1], 64)
	if err != nil {
		t.Fatalf("parse mean_volume %q: %v", mMean[1], err)
	}
	maxDB, err = strconv.ParseFloat(mMax[1], 64)
	if err != nil {
		t.Fatalf("parse max_volume %q: %v", mMax[1], err)
	}
	return meanDB, maxDB
}

func TestBuildVoiceoverAudioFilterStudioPolish(t *testing.T) {
	af := buildVoiceoverAudioFilter(MuxVoiceoverOptions{
		Loudnorm:          true,
		StudioPolish:      true,
		LeadInMS:          350,
		MaxTempo:          1.15,
		TargetLUFS:        -14.0,
		KeepVideoDuration: true,
	}, 12*time.Second, 8*time.Second)

	for _, want := range []string{"adelay=350|350", "highpass=f=80", "lowpass=f=15000", "acompressor=", "loudnorm=I=-14.0:TP=-1.5:LRA=9", "apad=whole_dur=12.000"} {
		if !strings.Contains(af, want) {
			t.Errorf("StudioPolish filter %q missing %q", af, want)
		}
	}
}

func TestWriteCleanAmbientWAVWithMood(t *testing.T) {
	tmpDir := t.TempDir()
	moods := []string{"easter", "christmas", "newyear", "halloween", ""}
	rawByMood := make(map[string][]byte, len(moods))

	for _, mood := range moods {
		label := mood
		if label == "" {
			label = "default"
		}
		p := filepath.Join(tmpDir, "ambient-"+label+".wav")
		if err := card.WriteCleanAmbientWAVWithMood(p, 3.0, mood); err != nil {
			t.Fatalf("WriteCleanAmbientWAVWithMood(%q): %v", label, err)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		rawByMood[label] = raw

		if gotDur := parsePCMWAVDurationSecs(raw); math.Abs(gotDur-3.0) > 0.01 {
			t.Fatalf("mood=%s duration=%.4fs, want 3.0s", label, gotDur)
		}
		if len(raw) < 44 {
			t.Fatalf("mood=%s wav too short: %d", label, len(raw))
		}
		pcm := raw[44:]
		numFrames := len(pcm) / 4
		var maxAbs int32
		var maxDelta int32
		var prevL, prevR int32
		for i := 0; i < numFrames; i++ {
			l := int32(int16(binary.LittleEndian.Uint16(pcm[i*4 : i*4+2])))
			r := int32(int16(binary.LittleEndian.Uint16(pcm[i*4+2 : i*4+4])))
			for _, v := range []int32{l, r} {
				if v < 0 {
					v = -v
				}
				if v > maxAbs {
					maxAbs = v
				}
			}
			if i > 0 {
				dl := l - prevL
				if dl < 0 {
					dl = -dl
				}
				dr := r - prevR
				if dr < 0 {
					dr = -dr
				}
				if dl > maxDelta {
					maxDelta = dl
				}
				if dr > maxDelta {
					maxDelta = dr
				}
			}
			prevL, prevR = l, r

			// Raised-cosine fade-in / fade-out near boundaries.
			if i < 100 || i >= numFrames-100 {
				al, ar := l, r
				if al < 0 {
					al = -al
				}
				if ar < 0 {
					ar = -ar
				}
				if al > 2 || ar > 2 {
					t.Fatalf("mood=%s boundary sample %d too loud: L=%d R=%d", label, i, l, r)
				}
			}
		}

		peakNorm := float64(maxAbs) / 32767.0
		if peakNorm <= 0 {
			t.Fatalf("mood=%s expected non-zero signal", label)
		}
		peakDBFS := 20.0 * math.Log10(peakNorm)
		if peakDBFS > -30.0 {
			t.Fatalf("mood=%s peak=%.2f dBFS (norm=%.5f), want <= -30.0 dBFS", label, peakDBFS, peakNorm)
		}
		deltaNorm := float64(maxDelta) / 32767.0
		if deltaNorm > 0.002 {
			t.Fatalf("mood=%s click/discontinuity detected: maxDelta=%d (norm=%.6f > 0.002)", label, maxDelta, deltaNorm)
		}
	}

	// Default compatibility: WriteCleanAmbientWAV matches WriteCleanAmbientWAVWithMood("", ...).
	compatPath := filepath.Join(tmpDir, "compat.wav")
	if err := card.WriteCleanAmbientWAV(compatPath, 3.0); err != nil {
		t.Fatalf("WriteCleanAmbientWAV: %v", err)
	}
	compatRaw, err := os.ReadFile(compatPath)
	if err != nil {
		t.Fatalf("read compat wav: %v", err)
	}
	if !bytes.Equal(compatRaw, rawByMood["default"]) {
		t.Fatalf("WriteCleanAmbientWAV bytes differ from WriteCleanAmbientWAVWithMood default")
	}

	// Distinct harmonic voicings across seasonal moods.
	labels := []string{"easter", "christmas", "newyear", "halloween", "default"}
	for i := 0; i < len(labels); i++ {
		for j := i + 1; j < len(labels); j++ {
			if bytes.Equal(rawByMood[labels[i]], rawByMood[labels[j]]) {
				t.Errorf("moods %q and %q produced identical waveforms", labels[i], labels[j])
			}
		}
	}
}

func TestMuxVoiceoverBedPathSecurityValidation(t *testing.T) {
	binDir := t.TempDir()
	fakeFFmpeg := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(fakeFFmpeg, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	muxer := NewMuxer(WithFFmpegBinary(fakeFFmpeg), WithFFprobeBinary(""))

	tmp := t.TempDir()
	vidPath := filepath.Join(tmp, "video.mp4")
	voPath := filepath.Join(tmp, "vo.wav")
	outPath := filepath.Join(tmp, "out.mp4")
	emptyBed := filepath.Join(tmp, "empty.wav")
	if err := os.WriteFile(emptyBed, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	badBedPaths := []struct {
		name string
		path string
	}{
		{name: "relative simple", path: "bed.wav"},
		{name: "relative nested", path: "relative/path/bed.wav"},
		{name: "leading dash flag", path: "-i"},
		{name: "leading dash filter flag", path: "-filter_complex"},
		{name: "leading dash filename", path: "-bed.wav"},
		{name: "file url prefix", path: "file:///tmp/bed.wav"},
		{name: "file colon prefix", path: "file:/etc/passwd"},
		{name: "http url prefix", path: "http://example.com/bed.wav"},
		{name: "nul byte", path: filepath.Join(tmp, "bad\x00bed.wav")},
		{name: "nonexistent absolute", path: filepath.Join(tmp, "does-not-exist.wav")},
		{name: "directory", path: tmp},
		{name: "empty file", path: emptyBed},
	}

	for _, tc := range badBedPaths {
		t.Run(tc.name, func(t *testing.T) {
			err := muxer.MuxVoiceover(context.Background(), vidPath, voPath, outPath, MuxVoiceoverOptions{
				BedPath:   tc.path,
				BedGainDB: -25.0,
			})
			if !errors.Is(err, ErrInvalidMedia) {
				t.Fatalf("MuxVoiceover(BedPath=%q) err = %v, want ErrInvalidMedia", tc.path, err)
			}
		})
	}
}

func TestMuxVoiceoverWithSidechainDuckedBedAndProbe(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	ffprobeBin, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not available")
	}

	muxer := NewMuxer()
	tmpDir := t.TempDir()
	videoPath := filepath.Join(tmpDir, "reel.mp4")
	voPath := filepath.Join(tmpDir, "vo.wav")
	bedPath := filepath.Join(tmpDir, "bed.wav")
	outPath := filepath.Join(tmpDir, "out.mp4")

	// Render a short 10s silent event Reel, plus clean seasonal bed and voice WAV.
	res, err := card.RenderReelWithOptions(context.Background(), card.Spec{
		Template:      card.TemplateEvent,
		Headline:      "Silvester 2026",
		SeasonalTheme: "newyear",
	}, card.DefaultZenitTheme(), card.ReelOptions{TargetDurationSecs: 10.0})
	if err != nil {
		t.Fatalf("RenderReel: %v", err)
	}
	if err := os.WriteFile(videoPath, res.Data, 0o600); err != nil {
		t.Fatalf("write video: %v", err)
	}
	if err := card.WriteCleanAmbientWAV(voPath, 4.0); err != nil {
		t.Fatalf("write vo wav: %v", err)
	}
	if err := card.WriteCleanAmbientWAVWithMood(bedPath, 10.5, "newyear"); err != nil {
		t.Fatalf("write bed wav: %v", err)
	}

	voBytes, err := os.ReadFile(voPath)
	if err != nil {
		t.Fatalf("read vo bytes: %v", err)
	}
	if got := muxer.ProbeAudioDurationSecs(context.Background(), voBytes, "audio/wav"); got < 3.8 || got > 4.2 {
		t.Errorf("ProbeAudioDurationSecs = %.2f, want ~4.0", got)
	}
	if got := parsePCMWAVDurationSecs(voBytes); got < 3.9 || got > 4.1 {
		t.Errorf("parsePCMWAVDurationSecs = %.2f, want ~4.0", got)
	}

	inVideoDur, err := muxer.ProbeDuration(context.Background(), videoPath)
	if err != nil {
		t.Fatalf("ProbeDuration(in): %v", err)
	}

	err = muxer.MuxVoiceover(context.Background(), videoPath, voPath, outPath, MuxVoiceoverOptions{
		Loudnorm:          true,
		StudioPolish:      true,
		LeadInMS:          350,
		TargetLUFS:        -14.0,
		KeepVideoDuration: true,
		BedPath:           bedPath,
		BedGainDB:         -25.0,
	})
	if err != nil {
		t.Fatalf("MuxVoiceover with ducked bed failed: %v", err)
	}
	info, err := os.Stat(outPath)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty muxed mp4, err=%v", err)
	}

	// Verify exact duration preservation against source video.
	outDur, err := muxer.ProbeDuration(context.Background(), outPath)
	if err != nil {
		t.Fatalf("ProbeDuration(out): %v", err)
	}
	assertDurationNear(t, "voiceover_bed output", outDur, inVideoDur, 250*time.Millisecond)

	// Verify stereo 48 kHz AAC stream and +faststart moov placement.
	codec, sampleRate, channels := probeAudioStreamInfo(t, ffprobeBin, outPath)
	if codec != "aac" {
		t.Errorf("audio codec = %q, want aac", codec)
	}
	if sampleRate != "48000" {
		t.Errorf("audio sample_rate = %q, want 48000", sampleRate)
	}
	if channels != "2" {
		t.Errorf("audio channels = %q, want 2", channels)
	}
	assertMP4Faststart(t, outPath)

	// Verify real ffmpeg volumedetect: audible audio (> -45 dB) and zero clipping (<= 0.0 dB).
	meanDB, maxDB := probeVolumeDetect(t, ffmpegBin, outPath)
	t.Logf("voiceover_bed volumedetect: mean_volume=%.1f dB, max_volume=%.1f dB, in_dur=%v, out_dur=%v", meanDB, maxDB, inVideoDur, outDur)
	if meanDB <= -45.0 {
		t.Errorf("mean_volume = %.1f dB, want > -45.0 dB (audible audio)", meanDB)
	}
	if maxDB > 0.0 {
		t.Errorf("max_volume = %.1f dB, want <= 0.0 dB (zero clipping)", maxDB)
	}

	// Verify 2-pass loudnorm measurement helper on real audio.
	lm, merr := muxer.MeasureLoudnorm(context.Background(), voPath, MuxVoiceoverOptions{
		Loudnorm:     true,
		StudioPolish: true,
		TargetLUFS:   -14.0,
	})
	if merr != nil {
		t.Fatalf("MeasureLoudnorm failed: %v", merr)
	}
	if !lm.valid() {
		t.Fatalf("expected valid LoudnormMeasurement, got %+v", lm)
	}
}
