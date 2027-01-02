package media

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMuxVoiceoverNormalizeOptions(t *testing.T) {
	tests := []struct {
		name string
		in   MuxVoiceoverOptions
		want MuxVoiceoverOptions
	}{
		{
			name: "zero defaults",
			in:   MuxVoiceoverOptions{},
			want: MuxVoiceoverOptions{
				MaxTempo:   1.15,
				TargetLUFS: -14.0,
				LeadInMS:   0,
			},
		},
		{
			name: "negative max tempo uses default",
			in:   MuxVoiceoverOptions{MaxTempo: -2.0, TargetLUFS: 0, LeadInMS: -50},
			want: MuxVoiceoverOptions{MaxTempo: 1.15, TargetLUFS: -14.0, LeadInMS: 0},
		},
		{
			name: "clamp below lower bounds",
			in:   MuxVoiceoverOptions{MaxTempo: 0.5, TargetLUFS: -40.0, LeadInMS: -1},
			want: MuxVoiceoverOptions{MaxTempo: 1.0, TargetLUFS: -24.0, LeadInMS: 0},
		},
		{
			name: "clamp above upper bounds",
			in:   MuxVoiceoverOptions{MaxTempo: 2.5, TargetLUFS: -3.0, LeadInMS: 9999},
			want: MuxVoiceoverOptions{MaxTempo: 1.5, TargetLUFS: -9.0, LeadInMS: 3000},
		},
		{
			name: "NaN and Inf fall back to defaults",
			in:   MuxVoiceoverOptions{MaxTempo: math.NaN(), TargetLUFS: math.Inf(-1)},
			want: MuxVoiceoverOptions{MaxTempo: 1.15, TargetLUFS: -14.0, LeadInMS: 0},
		},
		{
			name: "valid custom values preserved",
			in:   MuxVoiceoverOptions{Loudnorm: true, LeadInMS: 250, MaxTempo: 1.25, TargetLUFS: -16.0, KeepVideoDuration: true},
			want: MuxVoiceoverOptions{Loudnorm: true, LeadInMS: 250, MaxTempo: 1.25, TargetLUFS: -16.0, KeepVideoDuration: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeVoiceoverOptions(tc.in)
			if got != tc.want {
				t.Fatalf("normalizeVoiceoverOptions(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestMuxVoiceoverAudioFilterChain(t *testing.T) {
	tests := []struct {
		name     string
		opts     MuxVoiceoverOptions
		videoDur time.Duration
		audioDur time.Duration
		wantAF   string
		wantFlag string
		noFlag   string
	}{
		{
			name:     "empty options no filter falls back to shortest",
			opts:     MuxVoiceoverOptions{},
			videoDur: 6 * time.Second,
			audioDur: 2 * time.Second,
			wantAF:   "",
			wantFlag: "-shortest",
			noFlag:   "-t",
		},
		{
			name: "short speech in 6s video pads without atempo or afade",
			opts: MuxVoiceoverOptions{
				Loudnorm:          true,
				LeadInMS:          200,
				KeepVideoDuration: true,
			},
			videoDur: 6 * time.Second,
			audioDur: 2 * time.Second,
			wantAF:   "adelay=200|200,highpass=f=80,loudnorm=I=-14.0:TP=-1.5:LRA=11,apad=whole_dur=6.000",
			wantFlag: "-t 6.000",
			noFlag:   "-shortest",
		},
		{
			name: "slightly long 4.4s speech in 4s video fits with atempo and no afade",
			opts: MuxVoiceoverOptions{
				Loudnorm:          true,
				KeepVideoDuration: true,
			},
			videoDur: 4 * time.Second,
			audioDur: 4400 * time.Millisecond,
			wantAF:   "atempo=1.14,highpass=f=80,loudnorm=I=-14.0:TP=-1.5:LRA=11,apad=whole_dur=4.000",
			wantFlag: "-t 4.000",
			noFlag:   "-shortest",
		},
		{
			name: "much longer 8s speech in 4s video clamps atempo to 1.15 and appends afade",
			opts: MuxVoiceoverOptions{
				Loudnorm:          true,
				KeepVideoDuration: true,
			},
			videoDur: 4 * time.Second,
			audioDur: 8 * time.Second,
			wantAF:   "atempo=1.15,highpass=f=80,loudnorm=I=-14.0:TP=-1.5:LRA=11,apad=whole_dur=4.000,afade=t=out:st=3.650:d=0.35",
			wantFlag: "-t 4.000",
			noFlag:   "-shortest",
		},
		{
			name: "ratio <= 1.01 omits atempo",
			opts: MuxVoiceoverOptions{
				KeepVideoDuration: true,
			},
			videoDur: 4 * time.Second,
			audioDur: 3880 * time.Millisecond, // avail = 3.85s, ratio = 1.0077 <= 1.01
			wantAF:   "apad=whole_dur=4.000",
			wantFlag: "-t 4.000",
			noFlag:   "-shortest",
		},
		{
			name: "maxTempo=1.0 disables speedup and still fades overflowing speech",
			opts: MuxVoiceoverOptions{
				MaxTempo:          1.0,
				KeepVideoDuration: true,
			},
			videoDur: 4 * time.Second,
			audioDur: 5 * time.Second,
			wantAF:   "apad=whole_dur=4.000,afade=t=out:st=3.650:d=0.35",
			wantFlag: "-t 4.000",
			noFlag:   "-shortest",
		},
		{
			name: "very short video clamps fade start to zero and skips atempo when avail <= 1s",
			opts: MuxVoiceoverOptions{
				KeepVideoDuration: true,
			},
			videoDur: 200 * time.Millisecond,
			audioDur: 1 * time.Second,
			wantAF:   "apad=whole_dur=0.200,afade=t=out:st=0.000:d=0.35",
			wantFlag: "-t 0.200",
			noFlag:   "-shortest",
		},
		{
			name: "disabled ffprobe (zero durations) keeps loudnorm and leadIn and falls back to shortest",
			opts: MuxVoiceoverOptions{
				Loudnorm:          true,
				LeadInMS:          150,
				TargetLUFS:        -16.0,
				KeepVideoDuration: true,
			},
			videoDur: 0,
			audioDur: 0,
			wantAF:   "adelay=150|150,highpass=f=80,loudnorm=I=-16.0:TP=-1.5:LRA=11",
			wantFlag: "-shortest",
			noFlag:   "-t",
		},
		{
			name: "probed video with unknown audio duration still preserves video duration",
			opts: MuxVoiceoverOptions{
				Loudnorm:          true,
				KeepVideoDuration: true,
			},
			videoDur: 5 * time.Second,
			audioDur: 0,
			wantAF:   "highpass=f=80,loudnorm=I=-14.0:TP=-1.5:LRA=11,apad=whole_dur=5.000",
			wantFlag: "-t 5.000",
			noFlag:   "-shortest",
		},
		{
			name: "clamped LeadInMS, MaxTempo, and TargetLUFS reflected in filter",
			opts: MuxVoiceoverOptions{
				Loudnorm:          true,
				LeadInMS:          5000,
				MaxTempo:          2.0,
				TargetLUFS:        -5.0,
				KeepVideoDuration: true,
			},
			videoDur: 8 * time.Second,
			audioDur: 10 * time.Second,
			wantAF:   "atempo=1.50,adelay=3000|3000,highpass=f=80,loudnorm=I=-9.0:TP=-1.5:LRA=11,apad=whole_dur=8.000,afade=t=out:st=7.650:d=0.35",
			wantFlag: "-t 8.000",
			noFlag:   "-shortest",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotAF := buildVoiceoverAudioFilter(tc.opts, tc.videoDur, tc.audioDur)
			if gotAF != tc.wantAF {
				t.Fatalf("buildVoiceoverAudioFilter() = %q, want %q", gotAF, tc.wantAF)
			}

			args := muxVoiceoverFFmpegArgs("/tmp/v.mp4", "/tmp/a.wav", "/tmp/out.mp4", tc.opts, tc.videoDur, tc.audioDur)
			joined := strings.Join(args, " ")

			for _, req := range []string{
				"-filter_threads 1",
				"-map 0:v:0",
				"-map 1:a:0",
				"-c:v copy",
				"-threads 2",
				"-c:a aac",
				"-profile:a aac_low",
				"-b:a 128k",
				"-ar 48000",
				"-ac 2",
				"-movflags +faststart",
			} {
				if !strings.Contains(joined, req) {
					t.Errorf("args missing %q in %q", req, joined)
				}
			}

			if tc.wantAF == "" {
				if strings.Contains(joined, "-af") {
					t.Errorf("unexpected -af in %q", joined)
				}
			} else if !strings.Contains(joined, "-af "+tc.wantAF) {
				t.Errorf("args missing -af %q in %q", tc.wantAF, joined)
			}

			if tc.wantFlag != "" && !strings.Contains(joined, tc.wantFlag) {
				t.Errorf("args missing %q in %q", tc.wantFlag, joined)
			}
			if tc.noFlag != "" {
				for _, a := range args {
					if a == tc.noFlag {
						t.Errorf("args unexpectedly contained %q in %q", tc.noFlag, joined)
					}
				}
			}
		})
	}
}

func TestProbeResolutionAndValidation(t *testing.T) {
	var nilMuxer *Muxer
	if nilMuxer.ProbeAvailable() {
		t.Fatal("expected nil Muxer ProbeAvailable() == false")
	}
	if _, err := nilMuxer.ProbeDuration(context.Background(), "/tmp/video.mp4"); !errors.Is(err, ErrFFprobeUnavailable) {
		t.Fatalf("nil Muxer ProbeDuration err = %v, want ErrFFprobeUnavailable", err)
	}

	// Empty ffmpeg override disables ffprobe unless WithFFprobeBinary is also set.
	disabledFFmpeg := NewMuxer(WithFFmpegBinary(""))
	if disabledFFmpeg.ProbeAvailable() {
		t.Fatal("expected WithFFmpegBinary(\"\") to disable ProbeAvailable()")
	}
	if _, err := disabledFFmpeg.ProbeDuration(context.Background(), "/tmp/video.mp4"); !errors.Is(err, ErrFFprobeUnavailable) {
		t.Fatalf("disabled ffprobe err = %v, want ErrFFprobeUnavailable", err)
	}

	// Explicit empty ffprobe override disables ffprobe even when ffmpeg is default.
	disabledProbe := NewMuxer(WithFFprobeBinary(""))
	if disabledProbe.ProbeAvailable() {
		t.Fatal("expected WithFFprobeBinary(\"\") to disable ProbeAvailable()")
	}

	// Explicit nonexistent ffprobe override must not fall back to PATH.
	missingProbe := NewMuxer(WithFFprobeBinary("zenitcast-definitely-missing-ffprobe-binary"))
	if missingProbe.ProbeAvailable() {
		t.Fatal("expected missing explicit ffprobe override to report ProbeAvailable() == false")
	}

	// Explicit ffprobe override works even when ffmpeg is disabled.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	explicitProbe := NewMuxer(WithFFmpegBinary(""), WithFFprobeBinary(exe))
	if explicitProbe.Available() {
		t.Fatal("expected ffmpeg to remain disabled")
	}
	if !explicitProbe.ProbeAvailable() {
		t.Fatal("expected explicit ffprobe override to be available")
	}

	// Sibling ffprobe next to ffmpeg is preferred.
	binDir := t.TempDir()
	fakeFFmpeg := filepath.Join(binDir, "ffmpeg")
	fakeFFprobe := filepath.Join(binDir, "ffprobe")
	if err := os.WriteFile(fakeFFmpeg, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeFFprobe, []byte("#!/bin/sh\necho 3.250000\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	siblingMuxer := NewMuxer(WithFFmpegBinary(fakeFFmpeg))
	if got := siblingMuxer.resolveProbePath(); got != fakeFFprobe {
		t.Fatalf("resolveProbePath() = %q, want sibling %q", got, fakeFFprobe)
	}
	dur, err := siblingMuxer.ProbeDuration(context.Background(), filepath.Join(binDir, "sample.mp4"))
	if err != nil {
		t.Fatalf("ProbeDuration with sibling fake ffprobe: %v", err)
	}
	if dur != 3250*time.Millisecond {
		t.Fatalf("ProbeDuration = %v, want 3.25s", dur)
	}

	// Reject relative, empty, flag-like, protocol-like, and NUL paths.
	badPaths := []string{
		"",
		"   ",
		"relative/video.mp4",
		"-v",
		"-i.mp4",
		"http://example.com/video.mp4",
		"file:/etc/passwd",
		"concat:/tmp/a.mp4|/tmp/b.mp4",
		"/tmp/bad\x00path.mp4",
	}
	for _, p := range badPaths {
		if _, err := siblingMuxer.ProbeDuration(context.Background(), p); !errors.Is(err, ErrInvalidMedia) {
			t.Errorf("ProbeDuration(%q) err = %v, want ErrInvalidMedia", p, err)
		}
	}

	// MuxVoiceover rejects relative/flag paths and missing ffmpeg cleanly.
	if err := disabledFFmpeg.MuxVoiceover(context.Background(), "/tmp/v.mp4", "/tmp/a.wav", "/tmp/o.mp4", MuxVoiceoverOptions{}); !errors.Is(err, ErrFFmpegUnavailable) {
		t.Fatalf("MuxVoiceover without ffmpeg err = %v, want ErrFFmpegUnavailable", err)
	}
	if err := siblingMuxer.MuxVoiceover(context.Background(), "rel.mp4", "/tmp/a.wav", "/tmp/o.mp4", MuxVoiceoverOptions{}); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("MuxVoiceover relative path err = %v, want ErrInvalidMedia", err)
	}
}

func TestProbeDurationIntegration(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	muxer := NewMuxer()
	if !muxer.ProbeAvailable() {
		t.Fatal("expected ProbeAvailable() == true when ffprobe is on PATH")
	}

	// Relative path must be rejected before invoking ffprobe.
	if _, err := muxer.ProbeDuration(context.Background(), "relative.mp4"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("ProbeDuration(relative) err = %v, want ErrInvalidMedia", err)
	}

	tmp := t.TempDir()
	vidPath := filepath.Join(tmp, "video4s.mp4")
	audPath := filepath.Join(tmp, "tone2_5s.wav")
	createSyntheticVideo(t, ffmpegBin, vidPath, 4.0)
	createSyntheticAudio(t, ffmpegBin, audPath, 2.5, 440)

	vidDur, err := muxer.ProbeDuration(context.Background(), vidPath)
	if err != nil {
		t.Fatalf("ProbeDuration(video): %v", err)
	}
	assertDurationNear(t, "video", vidDur, 4*time.Second, 200*time.Millisecond)

	audDur, err := muxer.ProbeDuration(context.Background(), audPath)
	if err != nil {
		t.Fatalf("ProbeDuration(audio): %v", err)
	}
	assertDurationNear(t, "audio", audDur, 2500*time.Millisecond, 150*time.Millisecond)
}

func TestMuxVoiceoverIntegration(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	ffprobeBin, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed")
	}

	muxer := NewMuxer()

	t.Run("6s video and 2s audio preserves full 6s video duration with AAC 48kHz stereo faststart", func(t *testing.T) {
		tmp := t.TempDir()
		vidPath := filepath.Join(tmp, "video6s.mp4")
		audPath := filepath.Join(tmp, "speech2s.wav")
		outPath := filepath.Join(tmp, "out.mp4")

		createSyntheticVideo(t, ffmpegBin, vidPath, 6.0)
		createSyntheticAudio(t, ffmpegBin, audPath, 2.0, 440)

		err := muxer.MuxVoiceover(context.Background(), vidPath, audPath, outPath, MuxVoiceoverOptions{
			Loudnorm:          true,
			LeadInMS:          200,
			KeepVideoDuration: true,
		})
		if err != nil {
			t.Fatalf("MuxVoiceover: %v", err)
		}

		gotDur, err := muxer.ProbeDuration(context.Background(), outPath)
		if err != nil {
			t.Fatalf("ProbeDuration(out): %v", err)
		}
		assertDurationNear(t, "6s video + 2s audio output", gotDur, 6*time.Second, 300*time.Millisecond)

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
	})

	t.Run("4s video and 4.4s audio applies atempo and stays ~4s cleanly", func(t *testing.T) {
		tmp := t.TempDir()
		vidPath := filepath.Join(tmp, "video4s.mp4")
		audPath := filepath.Join(tmp, "speech4_4s.wav")
		outPath := filepath.Join(tmp, "out.mp4")

		createSyntheticVideo(t, ffmpegBin, vidPath, 4.0)
		createSyntheticAudio(t, ffmpegBin, audPath, 4.4, 520)

		opts := MuxVoiceoverOptions{
			Loudnorm:          true,
			KeepVideoDuration: true,
		}
		if af := buildVoiceoverAudioFilter(opts, 4*time.Second, 4400*time.Millisecond); !strings.Contains(af, "atempo=1.14") {
			t.Fatalf("expected atempo=1.14 in filter chain, got %q", af)
		}

		if err := muxer.MuxVoiceover(context.Background(), vidPath, audPath, outPath, opts); err != nil {
			t.Fatalf("MuxVoiceover: %v", err)
		}

		gotDur, err := muxer.ProbeDuration(context.Background(), outPath)
		if err != nil {
			t.Fatalf("ProbeDuration(out): %v", err)
		}
		assertDurationNear(t, "4s video + 4.4s audio output", gotDur, 4*time.Second, 300*time.Millisecond)
		assertMP4Faststart(t, outPath)
	})

	t.Run("4s video and 8s audio clamps atempo at 1.15x with fade-out and stays ~4s cleanly", func(t *testing.T) {
		tmp := t.TempDir()
		vidPath := filepath.Join(tmp, "video4s.mp4")
		audPath := filepath.Join(tmp, "speech8s.wav")
		outPath := filepath.Join(tmp, "out.mp4")

		createSyntheticVideo(t, ffmpegBin, vidPath, 4.0)
		createSyntheticAudio(t, ffmpegBin, audPath, 8.0, 660)

		opts := MuxVoiceoverOptions{
			Loudnorm:          true,
			KeepVideoDuration: true,
		}
		af := buildVoiceoverAudioFilter(opts, 4*time.Second, 8*time.Second)
		if !strings.Contains(af, "atempo=1.15") || !strings.Contains(af, "afade=t=out:st=3.650:d=0.35") {
			t.Fatalf("expected atempo=1.15 and afade in filter chain, got %q", af)
		}

		if err := muxer.MuxVoiceover(context.Background(), vidPath, audPath, outPath, opts); err != nil {
			t.Fatalf("MuxVoiceover: %v", err)
		}

		gotDur, err := muxer.ProbeDuration(context.Background(), outPath)
		if err != nil {
			t.Fatalf("ProbeDuration(out): %v", err)
		}
		assertDurationNear(t, "4s video + 8s audio output", gotDur, 4*time.Second, 300*time.Millisecond)
		assertMP4Faststart(t, outPath)
	})

	t.Run("graceful fallback when ffprobe disabled", func(t *testing.T) {
		tmp := t.TempDir()
		vidPath := filepath.Join(tmp, "video3s.mp4")
		audPath := filepath.Join(tmp, "speech1_5s.wav")
		outPath := filepath.Join(tmp, "out.mp4")

		createSyntheticVideo(t, ffmpegBin, vidPath, 3.0)
		createSyntheticAudio(t, ffmpegBin, audPath, 1.5, 440)

		noProbeMuxer := NewMuxer(WithFFprobeBinary(""))
		if err := noProbeMuxer.MuxVoiceover(context.Background(), vidPath, audPath, outPath, MuxVoiceoverOptions{
			Loudnorm:          true,
			KeepVideoDuration: true,
		}); err != nil {
			t.Fatalf("MuxVoiceover without ffprobe: %v", err)
		}
		gotDur, err := muxer.ProbeDuration(context.Background(), outPath)
		if err != nil {
			t.Fatalf("ProbeDuration(out): %v", err)
		}
		if gotDur <= 0 {
			t.Fatalf("expected positive output duration, got %v", gotDur)
		}
	})
}

func createSyntheticVideo(t *testing.T, ffmpegBin, outPath string, seconds float64) {
	t.Helper()
	out, err := exec.Command(ffmpegBin,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=160x160:d="+strconv.FormatFloat(seconds, 'f', 3, 64)+":r=15",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		outPath,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("create synthetic video %s: %v (%s)", outPath, err, out)
	}
}

func createSyntheticAudio(t *testing.T, ffmpegBin, outPath string, seconds float64, freq int) {
	t.Helper()
	out, err := exec.Command(ffmpegBin,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency="+strconv.Itoa(freq)+":duration="+strconv.FormatFloat(seconds, 'f', 3, 64)+":sample_rate=48000",
		"-ac", "1",
		outPath,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("create synthetic audio %s: %v (%s)", outPath, err, out)
	}
}

func probeAudioStreamInfo(t *testing.T, ffprobeBin, path string) (codec, sampleRate, channels string) {
	t.Helper()
	out, err := exec.Command(ffprobeBin,
		"-v", "error",
		"-select_streams", "a:0",
		"-show_entries", "stream=codec_name,sample_rate,channels",
		"-of", "default=noprint_wrappers=1",
		path,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe audio stream: %v (%s)", err, out)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "codec_name":
			codec = v
		case "sample_rate":
			sampleRate = v
		case "channels":
			channels = v
		}
	}
	return codec, sampleRate, channels
}

func assertDurationNear(t *testing.T, label string, got, want, tol time.Duration) {
	t.Helper()
	diff := got - want
	if diff < 0 {
		diff = -diff
	}
	if diff > tol {
		t.Fatalf("%s duration = %v, want %v ± %v", label, got, want, tol)
	}
}

func assertMP4Faststart(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	moovOff, mdatOff := -1, -1
	for off := 0; off+8 <= len(data); {
		sz := int(binary.BigEndian.Uint32(data[off : off+4]))
		boxType := string(data[off+4 : off+8])
		if sz == 1 && off+16 <= len(data) {
			sz = int(binary.BigEndian.Uint64(data[off+8 : off+16]))
		}
		if sz < 8 {
			break
		}
		switch boxType {
		case "moov":
			if moovOff == -1 {
				moovOff = off
			}
		case "mdat":
			if mdatOff == -1 {
				mdatOff = off
			}
		}
		off += sz
	}
	if moovOff == -1 || mdatOff == -1 {
		t.Fatalf("expected moov and mdat atoms in %s (moov=%d mdat=%d)", path, moovOff, mdatOff)
	}
	if moovOff >= mdatOff {
		t.Fatalf("expected moov (%d) before mdat (%d) for +faststart", moovOff, mdatOff)
	}
}

func TestParseAndBuildTwoPassLoudnorm(t *testing.T) {
	stderr := `
[Parsed_loudnorm_1 @ 0xabc]
{
	"input_i" : "-21.34",
	"input_tp" : "-3.10",
	"input_lra" : "6.80",
	"input_thresh" : "-31.50",
	"output_i" : "-14.02",
	"output_tp" : "-1.50",
	"output_lra" : "5.90",
	"output_thresh" : "-24.10",
	"normalization_type" : "linear",
	"target_offset" : "0.02"
}
`
	lm, ok := parseLoudnormMeasurement(stderr)
	if !ok {
		t.Fatal("expected valid loudnorm measurement")
	}
	af := buildVoiceoverAudioFilterWithMeasurement(MuxVoiceoverOptions{
		Loudnorm:          true,
		TwoPassLoudnorm:   true,
		StudioPolish:      true,
		TargetLUFS:        -14.0,
		KeepVideoDuration: true,
	}, 6*time.Second, 3*time.Second, lm)
	want := "loudnorm=I=-14.0:TP=-1.5:LRA=9:measured_I=-21.34:measured_TP=-3.10:measured_LRA=6.80:measured_thresh=-31.50:offset=0.02:linear=true"
	if !strings.Contains(af, want) {
		t.Fatalf("2-pass filter %q missing %q", af, want)
	}

	// Silence (-inf) must be rejected and fall back cleanly to 1-pass loudnorm.
	silenceStderr := `{"input_i":"-inf","input_tp":"-inf","input_lra":"0.00","input_thresh":"-70.00","target_offset":"inf"}`
	if got, ok := parseLoudnormMeasurement(silenceStderr); ok || got != nil {
		t.Fatalf("expected silence measurement rejection, got %+v ok=%v", got, ok)
	}
	if _, ok := parseLoudnormMeasurement("no json here"); ok {
		t.Fatal("expected malformed stderr to fail parse")
	}
	fallbackAF := buildVoiceoverAudioFilterWithMeasurement(MuxVoiceoverOptions{
		Loudnorm:     true,
		StudioPolish: true,
		TargetLUFS:   -14.0,
	}, 0, 0, nil)
	if strings.Contains(fallbackAF, "measured_I=") || !strings.Contains(fallbackAF, "loudnorm=I=-14.0:TP=-1.5:LRA=9") {
		t.Fatalf("expected 1-pass fallback filter, got %q", fallbackAF)
	}
}
