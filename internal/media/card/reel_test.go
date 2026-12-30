package card

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRenderReelScenesAllTemplates(t *testing.T) {
	theme := DefaultZenitTheme()
	cases := map[string]Spec{
		TemplatePricing: {
			Template:       TemplatePricing,
			Category:       "ZENIT FLEX",
			Badge:          "Zenit Flex Budget",
			Headline:       "Gameserver nach Stunde.",
			HeadlineAccent: "Mit Monatsdeckel.",
			Subline:        "3 GB RAM in Deutschland. Erster Start 60 Minuten frei.",
			Price:          "0,038 €",
			PriceUnit:      "/ Std.",
			PriceNote:      "1,00 € / Monat + Deckel 4,75 € (§ 19 UStG)",
			Specs: []SpecItem{
				{Label: "Grundbetrag", Value: "1,00 € / Monat"},
				{Label: "Monatsdeckel", Value: "4,75 € / Monat", Featured: true},
				{Label: "RAM-Bereich", Value: "2 bis 16 GB ECC"},
				{Label: "Netz & Speicher", Value: "1 Gbit/s · NVMe"},
			},
			Highlights: []string{"DDoS-Schutz", "3 Backups", "Deutschland"},
			CTA:        "Link in der Bio",
		},
		TemplateHardware: {
			Template:       TemplateHardware,
			Category:       "TECHNIK",
			Badge:          "Hardware",
			Headline:       "Technik ohne Floskeln.",
			HeadlineAccent: "Aus Deutschland.",
			Subline:        "Klare Eckdaten für deinen Gameserver.",
			Specs: []SpecItem{
				{Label: "RAM", Value: "DDR4 ECC", Subtext: "Fehlerkorrektur"},
				{Label: "Speicher", Value: "NVMe", Subtext: "Schnelle Zugriffe", Featured: true},
				{Label: "Netz", Value: "1 Gbit/s", Subtext: "Stabile Anbindung"},
				{Label: "Schutz", Value: "DDoS-Schutz", Subtext: "Automatisch inklusive"},
				{Label: "Backups", Value: "2 bis 3", Subtext: "Automatische Sicherung"},
				{Label: "Standort", Value: "Deutschland", Subtext: "Rechenzentrum DE"},
			},
			CTA: "Tarife vergleichen",
		},
		TemplateTip: {
			Template:       TemplateTip,
			Category:       "MINECRAFT",
			Badge:          "Anleitung",
			Headline:       "Modpacks sicher testen.",
			HeadlineAccent: "In drei Schritten.",
			Subline:        "Schütze deine Spielwelt vor jedem Update.",
			Highlights: []string{
				"Backup vor jeder Änderung anlegen",
				"Loader und Version sauber prüfen",
				"Neue Mods einzeln testen und Logs lesen",
			},
			CTA: "Guide im Wiki",
		},
		TemplateSpotlight: {
			Template:       TemplateSpotlight,
			Category:       "DISCORD BOTS",
			Badge:          "Bot-Hosting",
			Headline:       "Custom Discord Bots.",
			HeadlineAccent: "Vier Laufzeiten.",
			Specs: []SpecItem{
				{Label: "TypeScript / JS", Value: "Bun"},
				{Label: "JavaScript", Value: "Node.js"},
				{Label: "Python", Value: "Python"},
				{Label: "Java", Value: "Java / JDA", Featured: true},
			},
			Highlights: []string{"NVMe & ECC", "DDoS-Schutz", "Deutschland"},
		},
		TemplateDiscount: {
			Template:       TemplateDiscount,
			Category:       "RABATTE",
			Badge:          "Aufladebonus",
			Headline:       "Guthaben aufladen.",
			HeadlineAccent: "Bonus erhalten.",
			MetricValue:    "+20 %",
			MetricLabel:    "Bonus ab 50,00 €",
			Specs: []SpecItem{
				{Label: "ab 10,00 €", Value: "+5 % Bonus"},
				{Label: "ab 50,00 €", Value: "+20 % Bonus", Featured: true},
			},
			Highlights: []string{"Nur Stripe", "Ohne Code"},
		},
		TemplateQuote: {
			Template:    TemplateQuote,
			Category:    "ZENIT FLEX",
			Badge:       "Transparenz",
			QuoteText:   "Grundbetrag im Monat, minutengenau abgerechneter Stundenpreis und fester Monatsdeckel.",
			QuoteAuthor: "Zenit Hosting",
			QuoteRole:   "Standort Deutschland",
			Highlights:  []string{"DDR4 ECC & NVMe", "DDoS-Schutz"},
		},
	}
	for name, sp := range cases {
		scenes, err := RenderReelScenes(sp, theme)
		if err != nil {
			t.Fatalf("RenderReelScenes(%s): %v", name, err)
		}
		if len(scenes) < 3 || len(scenes) > 4 {
			t.Fatalf("RenderReelScenes(%s) got %d scenes, want 3..4", name, len(scenes))
		}
		for i, sc := range scenes {
			if sc.Bounds().Dx() != 1080 || sc.Bounds().Dy() != 1920 {
				t.Errorf("%s scene %d bounds = %v, want 1080x1920", name, i, sc.Bounds())
			}
		}
	}

	// Save keyframe previews for visual QA inspection.
	sampleDir := "/tmp/zenit-reel-qa"
	if err := os.MkdirAll(sampleDir, 0o755); err == nil {
		scenes, err := RenderReelScenes(cases[TemplatePricing], theme)
		if err == nil {
			for i, sc := range scenes {
				var buf bytes.Buffer
				if err := png.Encode(&buf, sc); err == nil {
					_ = os.WriteFile(filepath.Join(sampleDir, "reel-pricing-scene-"+string(rune('1'+i))+".png"), buf.Bytes(), 0o644)
				}
			}
		}
	}
}

func TestRenderReelMP4WithFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	res, err := RenderReel(context.Background(), Spec{
		Template:       TemplatePricing,
		Category:       "ZENIT FLEX",
		Badge:          "Zenit Flex Budget",
		Headline:       "Gameserver nach Stunde.",
		HeadlineAccent: "Mit Monatsdeckel.",
		Subline:        "3 GB RAM in Deutschland. Erster Start 60 Minuten frei.",
		Price:          "0,038 €",
		PriceUnit:      "/ Std.",
		PriceNote:      "1,00 € / Monat + Deckel 4,75 € (§ 19 UStG)",
		Specs: []SpecItem{
			{Label: "Grundbetrag", Value: "1,00 € / Monat"},
			{Label: "Monatsdeckel", Value: "4,75 € / Monat", Featured: true},
			{Label: "RAM-Bereich", Value: "2 bis 16 GB ECC"},
			{Label: "Netz & Speicher", Value: "1 Gbit/s · NVMe"},
		},
		Highlights: []string{"DDoS-Schutz", "3 Backups", "Deutschland"},
		CTA:        "Link in der Bio",
	}, DefaultZenitTheme())
	if err != nil {
		t.Fatalf("RenderReel: %v", err)
	}
	if res.MIMEType != "video/mp4" || res.Width != 1080 || res.Height != 1920 {
		t.Fatalf("unexpected reel meta: %+v", res)
	}
	if res.DurationMS < 10000 || res.DurationMS > 15000 {
		t.Fatalf("unexpected reel duration: %dms (want 10000..15000)", res.DurationMS)
	}
	if len(res.Data) < 8 || string(res.Data[4:8]) != "ftyp" {
		t.Fatalf("missing ftyp MP4 header, len=%d", len(res.Data))
	}
	assertReelMP4Metadata(t, res.Data)
	assertReelMP4AudioSilent(t, res.Data)
}

func assertReelMP4AudioSilent(t *testing.T, data []byte) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return
	}
	tmp := filepath.Join(t.TempDir(), "silent-check.mp4")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}
	pcm, err := exec.Command(
		ffmpeg, "-v", "error",
		"-i", tmp,
		"-vn", "-f", "s16le", "-acodec", "pcm_s16le", "-ar", "48000", "-ac", "2",
		"pipe:1",
	).Output()
	if err != nil {
		t.Fatalf("decode reel audio to pcm: %v", err)
	}
	if len(pcm) < 48000*4 {
		t.Fatalf("decoded reel audio unexpectedly short: %d bytes", len(pcm))
	}
	var maxAbs int32
	for off := 0; off+2 <= len(pcm); off += 2 {
		s := int32(int16(binary.LittleEndian.Uint16(pcm[off : off+2])))
		if s < 0 {
			s = -s
		}
		if s > maxAbs {
			maxAbs = s
		}
	}
	if maxAbs > 2 {
		t.Fatalf("expected silent default reel audio, got max abs decoded PCM sample %d", maxAbs)
	}
}

func assertReelMP4DurationApprox(t *testing.T, data []byte, wantSecs, tolSecs float64) {
	t.Helper()
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return
	}
	tmp := filepath.Join(t.TempDir(), "dur-check.mp4")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(
		ffprobe, "-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		tmp,
	).Output()
	if err != nil {
		t.Fatalf("ffprobe duration: %v", err)
	}
	got, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		t.Fatalf("parse ffprobe duration %q: %v", strings.TrimSpace(string(out)), err)
	}
	if math.Abs(got-wantSecs) > tolSecs {
		t.Fatalf("mp4 duration = %.3fs, want %.3fs ± %.3fs", got, wantSecs, tolSecs)
	}
}

func parsePCM16StereoWAV(t *testing.T, data []byte, wantSamples int) (left, right []int16) {
	t.Helper()
	wantBytes := 44 + wantSamples*4
	if len(data) != wantBytes {
		t.Fatalf("wav byte length = %d, want %d", len(data), wantBytes)
	}
	if string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" || string(data[12:16]) != "fmt " || string(data[36:40]) != "data" {
		t.Fatalf("invalid wav RIFF/WAVE/fmt/data markers")
	}
	if got := binary.LittleEndian.Uint32(data[4:8]); got != uint32(36+wantSamples*4) {
		t.Fatalf("RIFF size = %d, want %d", got, 36+wantSamples*4)
	}
	if got := binary.LittleEndian.Uint32(data[16:20]); got != 16 {
		t.Fatalf("fmt chunk size = %d, want 16", got)
	}
	if got := binary.LittleEndian.Uint16(data[20:22]); got != 1 {
		t.Fatalf("audio format = %d, want 1 (PCM)", got)
	}
	if got := binary.LittleEndian.Uint16(data[22:24]); got != 2 {
		t.Fatalf("channels = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint32(data[24:28]); got != 48000 {
		t.Fatalf("sample rate = %d, want 48000", got)
	}
	if got := binary.LittleEndian.Uint32(data[28:32]); got != 48000*4 {
		t.Fatalf("byte rate = %d, want %d", got, 48000*4)
	}
	if got := binary.LittleEndian.Uint16(data[32:34]); got != 4 {
		t.Fatalf("block align = %d, want 4", got)
	}
	if got := binary.LittleEndian.Uint16(data[34:36]); got != 16 {
		t.Fatalf("bits per sample = %d, want 16", got)
	}
	if got := binary.LittleEndian.Uint32(data[40:44]); got != uint32(wantSamples*4) {
		t.Fatalf("data size = %d, want %d", got, wantSamples*4)
	}

	left = make([]int16, wantSamples)
	right = make([]int16, wantSamples)
	off := 44
	for i := 0; i < wantSamples; i++ {
		left[i] = int16(binary.LittleEndian.Uint16(data[off : off+2]))
		right[i] = int16(binary.LittleEndian.Uint16(data[off+2 : off+4]))
		off += 4
	}
	return left, right
}

func TestWriteSilenceWAV(t *testing.T) {
	p := filepath.Join(t.TempDir(), "silence.wav")
	const dur = 12.5
	if err := writeSilenceWAV(p, dur); err != nil {
		t.Fatalf("writeSilenceWAV: %v", err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read silence wav: %v", err)
	}
	wantSamples := int(math.Round(dur * 48000))
	left, right := parsePCM16StereoWAV(t, raw, wantSamples)

	var sumSq float64
	var maxAbs int32
	for i := 0; i < wantSamples; i++ {
		for _, s := range []int16{left[i], right[i]} {
			v := int32(s)
			if v < 0 {
				v = -v
			}
			if v > maxAbs {
				maxAbs = v
			}
			sumSq += float64(v) * float64(v)
		}
	}
	rms := math.Sqrt(sumSq / float64(wantSamples*2))
	if rms != 0 || maxAbs != 0 {
		t.Fatalf("expected pure digital silence (rms=0, maxAbs=0), got rms=%f maxAbs=%d", rms, maxAbs)
	}
}

func TestWriteCleanAmbientWAV(t *testing.T) {
	for _, dur := range []float64{15.0, 1.4} {
		p := filepath.Join(t.TempDir(), "ambient.wav")
		if err := writeCleanAmbientWAV(p, dur); err != nil {
			t.Fatalf("writeCleanAmbientWAV(%.1f): %v", dur, err)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read ambient wav: %v", err)
		}
		wantSamples := int(math.Round(dur * 48000))
		left, right := parsePCM16StereoWAV(t, raw, wantSamples)

		var maxAbs int32
		var maxDelta int32
		var sumSq float64
		for i := 0; i < wantSamples; i++ {
			for _, ch := range [][]int16{left, right} {
				v := int32(ch[i])
				if v < 0 {
					v = -v
				}
				if v > maxAbs {
					maxAbs = v
				}
				sumSq += float64(v) * float64(v)
				if i > 0 {
					d := int32(ch[i]) - int32(ch[i-1])
					if d < 0 {
						d = -d
					}
					if d > maxDelta {
						maxDelta = d
					}
				}
			}
		}

		peakNorm := float64(maxAbs) / 32767.0
		if peakNorm <= 0 {
			t.Fatalf("dur=%.1f: expected non-zero ambient audio", dur)
		}
		peakDBFS := 20.0 * math.Log10(peakNorm)
		if peakNorm > 0.028 || peakDBFS > -28.0 {
			t.Fatalf("dur=%.1f: ambient peak too loud: norm=%.5f (%.2f dBFS), want <= 0.028 / <= -28 dBFS", dur, peakNorm, peakDBFS)
		}

		// Max sample-to-sample delta across the entire 15s (including t=2.5s, 5s, 10s)
		// must stay strictly tiny (no clicks/discontinuities). Theoretical bound for
		// our <= 440 Hz pad at <= 0.024 peak is ~30 PCM units (~0.00092 normalized).
		deltaNorm := float64(maxDelta) / 32767.0
		if deltaNorm > 0.002 {
			t.Fatalf("dur=%.1f: detected click/discontinuity: maxDelta=%d (norm=%.6f > 0.002)", dur, maxDelta, deltaNorm)
		}

		// Smooth fade-in and fade-out: first 100 samples and last 100 samples near 0.
		for i := 0; i < 100; i++ {
			if absInt16(left[i]) > 2 || absInt16(right[i]) > 2 {
				t.Fatalf("dur=%.1f: fade-in sample %d too loud: L=%d R=%d", dur, i, left[i], right[i])
			}
			tail := wantSamples - 1 - i
			if absInt16(left[tail]) > 2 || absInt16(right[tail]) > 2 {
				t.Fatalf("dur=%.1f: fade-out sample %d from end too loud: L=%d R=%d", dur, i, left[tail], right[tail])
			}
		}

		if sumSq == 0 {
			t.Fatalf("dur=%.1f: expected audible ambient pad energy", dur)
		}
	}
}

func absInt16(v int16) int32 {
	if v < 0 {
		return -int32(v)
	}
	return int32(v)
}

func TestValidateVoiceoverPath(t *testing.T) {
	dir := t.TempDir()
	validFile := filepath.Join(dir, "vo.wav")
	if err := writeSilenceWAV(validFile, 1.0); err != nil {
		t.Fatal(err)
	}
	emptyFile := filepath.Join(dir, "empty.wav")
	if err := os.WriteFile(emptyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := validateVoiceoverPath(validFile)
	if err != nil {
		t.Fatalf("validateVoiceoverPath(valid): %v", err)
	}
	if !filepath.IsAbs(got) || got != validFile {
		t.Fatalf("validateVoiceoverPath(valid) = %q, want %q", got, validFile)
	}

	bad := []string{
		"",
		"   ",
		"-i",
		"-foo.wav",
		"http://example.com/vo.mp3",
		"https://example.com/vo.mp3",
		"file:///etc/passwd",
		"file:/etc/passwd",
		"pipe:0",
		"concat:a.wav|b.wav",
		"lavfi:sine=f=440",
		dir,
		emptyFile,
		filepath.Join(dir, "does-not-exist.wav"),
	}
	for _, p := range bad {
		if _, err := validateVoiceoverPath(p); err == nil {
			t.Errorf("validateVoiceoverPath(%q) expected error, got nil", p)
		}
	}
}

func TestReelFFmpegArgsWithAudio(t *testing.T) {
	noVO := strings.Join(reelFFmpegArgsWithAudio("/tmp/s.wav", "/tmp/o.mp4", false), " ")
	if strings.Contains(noVO, "-af apad") {
		t.Fatalf("unexpected -af apad for non-voiceover args: %s", noVO)
	}
	for _, flag := range []string{"-tag:v avc1", "-profile:a aac_low", "-ar 48000", "-ac 2", "-b:a 128k", "-colorspace bt709", "-g 60", "-maxrate 8M", "-bufsize 16M", "-movflags +faststart", "-shortest"} {
		if !strings.Contains(noVO, flag) {
			t.Errorf("missing flag %q in non-voiceover args", flag)
		}
	}

	withVO := strings.Join(reelFFmpegArgsWithAudio("/tmp/vo.wav", "/tmp/o.mp4", true), " ")
	if !strings.Contains(withVO, "-af apad") {
		t.Fatalf("expected -af apad for voiceover args: %s", withVO)
	}
	if !strings.Contains(withVO, "-shortest") {
		t.Fatalf("expected -shortest for voiceover args: %s", withVO)
	}
}

func TestComputeReelSceneFramesExact(t *testing.T) {
	fadeFrames := max(1, int(math.Round(reelFadeSecs*reelFPS)))
	for _, sceneCount := range []int{3, 4} {
		for _, tc := range []struct {
			target float64
			wantS  float64
		}{
			{5.0, 10.0},
			{10.0, 10.0},
			{15.0, 15.0},
			{18.0, 18.0},
			{25.0, 25.0},
			{40.0, 25.0},
		} {
			durFrames, totalFrames := computeReelSceneFrames(sceneCount, fadeFrames, tc.target)
			wantTotal := int(math.Round(tc.wantS * reelFPS))
			if totalFrames != wantTotal {
				t.Fatalf("scenes=%d target=%.1f: totalFrames=%d, want %d", sceneCount, tc.target, totalFrames, wantTotal)
			}
			// Simulate exact frame emission loop.
			emitted := 0
			for i := 0; i < sceneCount; i++ {
				lead, trail := 0, 0
				if i > 0 {
					lead = fadeFrames
				}
				if i < sceneCount-1 {
					trail = fadeFrames
				}
				minReq := fadeFrames + 1
				if i > 0 && i < sceneCount-1 {
					minReq = 2*fadeFrames + 1
				}
				if durFrames[i] < minReq {
					t.Fatalf("scenes=%d target=%.1f scene=%d: durFrames=%d < min %d", sceneCount, tc.target, i, durFrames[i], minReq)
				}
				hold := max(1, durFrames[i]-lead-trail)
				emitted += hold
				if i < sceneCount-1 {
					emitted += fadeFrames
				}
			}
			if emitted != wantTotal {
				t.Fatalf("scenes=%d target=%.1f: emitted=%d != wantTotal=%d (durFrames=%v)", sceneCount, tc.target, emitted, wantTotal, durFrames)
			}
		}
	}
}

func TestRenderReelWithOptionsDurationAndAudioModes(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	spec := Spec{
		Template:       TemplateSpotlight,
		Category:       "ZENIT FLEX",
		Badge:          "Audio Test",
		Headline:       "Klare Reels ohne Brummen.",
		HeadlineAccent: "Flexibel vertonbar.",
		Specs: []SpecItem{
			{Label: "Audio", Value: "48 kHz AAC-LC"},
			{Label: "Format", Value: "1080×1920 30fps"},
		},
		CTA: "zenit-hosting.de",
	}

	// 1. TargetDurationSecs: 18 with silent default.
	res18, err := RenderReelWithOptions(context.Background(), spec, DefaultZenitTheme(), ReelOptions{
		TargetDurationSecs: 18,
	})
	if err != nil {
		t.Fatalf("RenderReelWithOptions(18s): %v", err)
	}
	if res18.DurationMS != 18000 {
		t.Fatalf("DurationMS = %d, want 18000", res18.DurationMS)
	}
	assertReelMP4Metadata(t, res18.Data)
	assertReelMP4AudioSilent(t, res18.Data)
	assertReelMP4DurationApprox(t, res18.Data, 18.0, 0.25)

	// 2. Ambient mode.
	resAmb, err := RenderReelWithOptions(context.Background(), spec, DefaultZenitTheme(), ReelOptions{
		Audio: ReelAudioOptions{Mode: ReelAudioAmbient},
	})
	if err != nil {
		t.Fatalf("RenderReelWithOptions(ambient): %v", err)
	}
	assertReelMP4Metadata(t, resAmb.Data)

	// 3. Voiceover mode with a short 2.5s WAV must NOT clip the Outro (apad)
	// and must NEVER delete the caller's voiceover file.
	voPath := filepath.Join(t.TempDir(), "short-voiceover.wav")
	if err := writeCleanAmbientWAV(voPath, 2.5); err != nil {
		t.Fatalf("write short voiceover: %v", err)
	}
	resVO, err := RenderReelWithOptions(context.Background(), spec, DefaultZenitTheme(), ReelOptions{
		Audio: ReelAudioOptions{
			Mode:          ReelAudioVoiceover,
			VoiceoverPath: voPath,
		},
	})
	if err != nil {
		t.Fatalf("RenderReelWithOptions(voiceover): %v", err)
	}
	assertReelMP4Metadata(t, resVO.Data)
	assertReelMP4DurationApprox(t, resVO.Data, float64(resVO.DurationMS)/1000.0, 0.25)
	if _, err := os.Stat(voPath); err != nil {
		t.Fatalf("caller voiceover file should not be removed: %v", err)
	}
}

func assertReelMP4Metadata(t *testing.T, data []byte) {
	t.Helper()

	// Walk top-level MP4 boxes to assert +faststart (moov before mdat).
	ftypOff, moovOff, mdatOff := -1, -1, -1
	for off := 0; off+8 <= len(data); {
		sz := int(binary.BigEndian.Uint32(data[off : off+4]))
		boxType := string(data[off+4 : off+8])
		if sz == 1 && off+16 <= len(data) {
			sz = int(binary.BigEndian.Uint64(data[off+8 : off+16]))
		} else if sz == 0 {
			sz = len(data) - off
		}
		if sz < 8 || off+sz > len(data) {
			t.Fatalf("malformed MP4 box %q at offset %d (size=%d, total=%d)", boxType, off, sz, len(data))
		}
		switch boxType {
		case "ftyp":
			if ftypOff < 0 {
				ftypOff = off
			}
		case "moov":
			if moovOff < 0 {
				moovOff = off
			}
		case "mdat":
			if mdatOff < 0 {
				mdatOff = off
			}
		}
		off += sz
	}
	if ftypOff != 0 {
		t.Fatalf("expected ftyp box at offset 0, got %d", ftypOff)
	}
	if moovOff < 0 || mdatOff < 0 {
		t.Fatalf("missing MP4 moov/mdat boxes: moov=%d mdat=%d", moovOff, mdatOff)
	}
	if moovOff >= mdatOff {
		t.Fatalf("expected moov before mdat (+faststart), got moov=%d mdat=%d", moovOff, mdatOff)
	}

	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return
	}
	tmp := filepath.Join(t.TempDir(), "reel.mp4")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}

	vOut, err := exec.Command(
		ffprobe, "-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=codec_name,codec_tag_string,width,height,pix_fmt,color_space,color_primaries,color_transfer,color_range",
		"-of", "default=noprint_wrappers=1",
		tmp,
	).Output()
	if err != nil {
		t.Fatalf("ffprobe video: %v", err)
	}
	vInfo := string(vOut)
	for _, want := range []string{
		"codec_name=h264",
		"codec_tag_string=avc1",
		"width=1080",
		"height=1920",
		"pix_fmt=yuv420p",
		"color_space=bt709",
		"color_primaries=bt709",
		"color_transfer=bt709",
		"color_range=tv",
	} {
		if !strings.Contains(vInfo, want) {
			t.Errorf("ffprobe video missing %q in:\n%s", want, vInfo)
		}
	}

	aOut, err := exec.Command(
		ffprobe, "-v", "error",
		"-select_streams", "a:0",
		"-show_entries", "stream=codec_name,sample_rate,channels",
		"-of", "default=noprint_wrappers=1",
		tmp,
	).Output()
	if err != nil {
		t.Fatalf("ffprobe audio: %v", err)
	}
	aInfo := string(aOut)
	for _, want := range []string{
		"codec_name=aac",
		"sample_rate=48000",
		"channels=2",
	} {
		if !strings.Contains(aInfo, want) {
			t.Errorf("ffprobe audio missing %q in:\n%s", want, aInfo)
		}
	}
}

func TestRenderReelContextCancelAndBoundedStderr(t *testing.T) {
	// Verify boundedStderrBuffer caps retained bytes cleanly.
	sb := newBoundedStderrBuffer(8)
	_, _ = sb.Write([]byte("12345"))
	_, _ = sb.Write([]byte("67890"))
	if got := sb.String(); got != "34567890" {
		t.Fatalf("boundedStderrBuffer = %q, want 34567890", got)
	}
	_, _ = sb.Write([]byte("abcdefghij"))
	if got := sb.String(); got != "cdefghij" {
		t.Fatalf("boundedStderrBuffer overwrite = %q, want cdefghij", got)
	}

	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake ffmpeg helper")
	}

	fakeBinDir := t.TempDir()
	customTmp := t.TempDir()
	t.Setenv("TMPDIR", customTmp)
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	fakeFFmpeg := filepath.Join(fakeBinDir, "ffmpeg")
	if err := os.WriteFile(fakeFFmpeg, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := RenderReel(ctx, Spec{Headline: "Cancel Reel"}, DefaultZenitTheme())
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context error on mid-encode cancel, got %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("RenderReel hung on cancel (%v)", elapsed)
	}
	entries, rerr := os.ReadDir(customTmp)
	if rerr != nil {
		t.Fatalf("readdir customTmp: %v", rerr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected tmpDir cleaned up on cancel, found leftover entries: %v", entries)
	}
}

func TestUpperDEAndReelTipContinuation(t *testing.T) {
	if got := upperDE("Außerdem"); got != "AUSSERDEM" {
		t.Fatalf("upperDE(Außerdem) = %q, want AUSSERDEM", got)
	}
	if got := upperDE("  zenit groß  "); got != "ZENIT GROSS" {
		t.Fatalf("upperDE(zenit groß) = %q, want ZENIT GROSS", got)
	}
	scenes, err := RenderReelScenes(Spec{
		Template:       TemplateTip,
		Category:       "MINECRAFT",
		Badge:          "Anleitung",
		Headline:       "Server sicher updaten.",
		HeadlineAccent: "In vier Schritten.",
		Highlights: []string{
			"Backup vor jeder Änderung anlegen",
			"Loader und Version prüfen",
			"Neue Mods einzeln testen",
			"Logs nach dem Start kontrollieren",
		},
		CTA: "Guide im Wiki",
	}, DefaultZenitTheme())
	if err != nil {
		t.Fatalf("RenderReelScenes(tip-4): %v", err)
	}
	if len(scenes) != 4 {
		t.Fatalf("got %d scenes, want 4", len(scenes))
	}
}
