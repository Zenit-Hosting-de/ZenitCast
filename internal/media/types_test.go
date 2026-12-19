package media

import "testing"

func TestFormatAspectRatio(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		width  int
		height int
		want   string
	}{
		// Invalid / zero / negative dimensions.
		{"zero-both", 0, 0, ""},
		{"zero-width", 0, 1080, ""},
		{"zero-height", 1920, 0, ""},
		{"neg-width", -1920, 1080, ""},
		{"neg-height", 1920, -1080, ""},
		{"neg-both", -100, -100, ""},

		// Exact canonical social/media ratios.
		{"square-1024", 1024, 1024, "1:1"},
		{"square-1080", 1080, 1080, "1:1"},
		{"landscape-1080p", 1920, 1080, "16:9"},
		{"landscape-720p", 1280, 720, "16:9"},
		{"portrait-9-16", 1080, 1920, "9:16"},
		{"portrait-4-5", 1080, 1350, "4:5"},
		{"portrait-4-5-1024", 1024, 1280, "4:5"},
		{"landscape-5-4", 1280, 1024, "5:4"},
		{"landscape-4-3", 1024, 768, "4:3"},
		{"landscape-4-3-vga", 640, 480, "4:3"},
		{"portrait-3-4", 768, 1024, "3:4"},
		{"landscape-3-2", 1536, 1024, "3:2"},
		{"portrait-2-3", 1024, 1536, "2:3"},

		// Near-canonical ratios within 2% tolerance.
		{"openai-16-9", 1792, 1024, "16:9"},
		{"openai-9-16", 1024, 1792, "9:16"},
		{"laptop-1366x768", 1366, 768, "16:9"},
		{"macroblock-1088", 1920, 1088, "16:9"},

		// Simplified non-canonical ratios.
		{"two-to-one", 2000, 1000, "2:1"},
		{"og-1200x630", 1200, 630, "40:21"},
		{"sixteen-ten", 1920, 1200, "8:5"},
		{"prime-dims", 137, 89, "137:89"},
		{"seven-by-five", 700, 500, "7:5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatAspectRatio(tc.width, tc.height); got != tc.want {
				t.Fatalf("FormatAspectRatio(%d, %d) = %q, want %q", tc.width, tc.height, got, tc.want)
			}
		})
	}
}
