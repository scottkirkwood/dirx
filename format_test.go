package dirx

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

var ansiStripRx = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func stripANSI(s string) string {
	return ansiStripRx.ReplaceAllString(s, "")
}

func TestFormat(t *testing.T) {
	sortedList := []*Stats{
		{
			ext:       "bat",
			firstFile: "readme.bat",
			count:     1234,
			bytes:     5678,
			smallest:  0,
			largest:   2345,
		},
	}
	tests := []struct {
		d    *DirX
		want string
	}{
		{
			d: &DirX{
				NoCommas: true,
				sorted:   sortedList,
			},
			want: ".bat 1234 5678",
		}, {
			d: &DirX{
				sorted: sortedList,
			},
			want: ".bat 1,234 5,678",
		},
	}
	for _, test := range tests {
		rows := test.d.formatRows()
		got := rows.getRow(0)
		if got != test.want {
			t.Errorf("geRow(0) = %q, want %q", got, test.want)
		}
	}
}

func TestFormatUnixMode(t *testing.T) {
	cases := []struct {
		mode os.FileMode
		want string
	}{
		{0644, "-rw-r--r--"},
		{0755, "-rwxr-xr-x"},
		{os.ModeDir | 0750, "drwxr-x---"},
		{os.ModeSymlink | 0777, "lrwxrwxrwx"},
		{os.ModeSetuid | 0755, "-rwsr-xr-x"},
		{os.ModeSetgid | 0644, "-rw-r-Sr--"},
		{os.ModeSticky | os.ModeDir | 0777, "drwxrwxrwt"},
	}
	for _, tc := range cases {
		if got := formatUnixMode(tc.mode); got != tc.want {
			t.Errorf("formatUnixMode(%v) = %q, want %q", tc.mode, got, tc.want)
		}
	}
}

func TestUnixMetadataGrouping(t *testing.T) {
	tmp := t.TempDir()
	script := filepath.Join(tmp, "deploy.sh")
	notes := filepath.Join(tmp, "notes.sh")
	pic1 := filepath.Join(tmp, "a.jpg")
	pic2 := filepath.Join(tmp, "b.jpeg")

	if err := os.WriteFile(script, []byte("#!/bin/sh\necho ok\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notes, []byte("# not executable\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pic1, []byte("1234"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pic2, []byte("567890"), 0644); err != nil {
		t.Fatal(err)
	}
	// Ensure exact permissions regardless of umask
	for _, p := range []struct {
		f string
		m os.FileMode
	}{{script, 0755}, {notes, 0644}, {pic1, 0644}, {pic2, 0644}} {
		if err := os.Chmod(p.f, p.m); err != nil {
			t.Fatal(err)
		}
	}

	d1 := time.Date(2024, 5, 10, 9, 0, 0, 0, time.Local)
	d2 := time.Date(2025, 8, 22, 14, 0, 0, 0, time.Local)
	_ = os.Chtimes(script, d1, d1)
	_ = os.Chtimes(notes, d1, d1)
	_ = os.Chtimes(pic1, d2, d2)
	_ = os.Chtimes(pic2, d2, d2)

	// 1. Group by mode only (like dirm -m): expects 2 groups (-rw-r--r-- with 3 files, -rwxr-xr-x with deploy.sh*)
	dxMode := NewDirX()
	dxMode.GroupMode = true
	if err := dxMode.Go(tmp); err != nil {
		t.Fatal(err)
	}
	dxMode.Sort()
	if len(dxMode.sorted) != 2 {
		t.Fatalf("GroupMode: got %d groups, want 2", len(dxMode.sorted))
	}
	if dxMode.sorted[0].mode != "-rw-r--r--" || dxMode.sorted[0].count != 3 {
		t.Errorf("GroupMode[0] = %+v, want -rw-r--r-- count=3", dxMode.sorted[0])
	}
	if dxMode.sorted[1].mode != "-rwxr-xr-x" || len(dxMode.sorted[1].sampleFiles) != 1 || dxMode.sorted[1].sampleFiles[0] != "deploy.sh*" {
		t.Errorf("GroupMode[1] = %+v, want -rwxr-xr-x sample=[deploy.sh*]", dxMode.sorted[1])
	}

	// 2. Group by mode + extension (-m -x): deploy.sh (0755) and notes.sh (0644) split, while a.jpg + b.jpeg (both 0644) merge!
	dxModeExt := NewDirX()
	dxModeExt.GroupMode = true
	dxModeExt.GroupExt = true
	if err := dxModeExt.Go(tmp); err != nil {
		t.Fatal(err)
	}
	if len(dxModeExt.sorted) != 3 {
		t.Fatalf("GroupMode+GroupExt: got %d groups, want 3", len(dxModeExt.sorted))
	}

	// 3. Group by owner + group + date (-b -d)
	dxOwnerDate := NewDirX()
	dxOwnerDate.GroupOwner = true
	dxOwnerDate.GroupGroup = true
	dxOwnerDate.GroupDate = true
	if err := dxOwnerDate.Go(tmp); err != nil {
		t.Fatal(err)
	}
	if len(dxOwnerDate.sorted) != 2 {
		t.Fatalf("GroupOwner+GroupGroup+GroupDate: got %d groups, want 2 (2024-05-10 and 2025-08-22)", len(dxOwnerDate.sorted))
	}
	for _, st := range dxOwnerDate.sorted {
		if st.owner == "" || st.group == "" {
			t.Errorf("expected non-empty owner/group, got owner=%q group=%q", st.owner, st.group)
		}
	}
}

func TestTerminalWidthTruncationAndWideWrap(t *testing.T) {
	dx := &DirX{
		GroupMode:  true,
		ShowHeader: true,
		TermWidth:  45,
		sorted: []*Stats{
			{
				mode:        "-rw-r--r--",
				count:       5,
				bytes:       12345,
				sampleFiles: []string{"alpha.txt", "bravo.txt", "charlie.txt", "delta.txt", "echo.txt"},
			},
		},
	}

	// Truncated single-line mode
	var buf bytes.Buffer
	dx.WriteTo(&buf)
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if w := utf8.RuneCountInString(line); w > 45 {
			t.Errorf("line %q width = %d, exceeds TermWidth 45", line, w)
		}
	}
	if !strings.Contains(buf.String(), "..") {
		t.Errorf("expected truncated sample files to end with '..', got:\n%s", buf.String())
	}

	// Wide multi-line wrap mode (-w)
	dx.Wide = true
	buf.Reset()
	dx.WriteTo(&buf)
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected wrapped output across multiple lines in wide mode, got:\n%s", buf.String())
	}
	for _, line := range lines {
		if w := utf8.RuneCountInString(line); w > 45 {
			t.Errorf("wide line %q width = %d, exceeds TermWidth 45", line, w)
		}
	}
	if !strings.Contains(buf.String(), "echo.txt") {
		t.Errorf("expected wide mode to include final file 'echo.txt', got:\n%s", buf.String())
	}
}

func TestANSIColorsPreserveColumnAlignmentAndAutoPipe(t *testing.T) {
	makeDX := func(colorMode string) *DirX {
		return &DirX{
			GroupMode:  true,
			GroupExt:   true,
			ShowAvg:    true,
			ShowHeader: true,
			ShowTotals: true,
			ColorMode:  colorMode,
			TotalFiles: 4,
			TotalBytes: 250 * 1024 * 1024,
			TotalDirs:  2,
			sorted: []*Stats{
				{
					mode:  "-rwxr-xr-x",
					ext:   "go",
					count: 3,
					bytes: 1500,
				},
				{
					mode:  "-rw-r--r--",
					ext:   "zip",
					count: 1,
					bytes: 250*1024*1024 - 1500,
				},
			},
		}
	}

	var plainBuf, autoBuf, colorBuf bytes.Buffer
	makeDX("never").WriteTo(&plainBuf)
	makeDX("auto").WriteTo(&autoBuf)
	makeDX("always").WriteTo(&colorBuf)

	// "auto" writing to non-TTY bytes.Buffer must emit zero ANSI codes
	if autoBuf.String() != plainBuf.String() {
		t.Errorf("auto mode on non-TTY writer emitted ANSI or differed from plain:\ngot:  %q\nwant: %q", autoBuf.String(), plainBuf.String())
	}

	// "always" must emit ANSI codes, and stripping ANSI must match plain alignment character-for-character
	if !strings.Contains(colorBuf.String(), "\033[") {
		t.Errorf("expected ANSI escape codes in ColorMode='always', got:\n%s", colorBuf.String())
	}
	stripped := stripANSI(colorBuf.String())
	if stripped != plainBuf.String() {
		t.Errorf("ANSI colored output misaligned columns after stripping ANSI:\ngot:\n%s\nwant:\n%s", stripped, plainBuf.String())
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestProgressFormattingAndLifecycle(t *testing.T) {
	line := formatProgressLine(5, 10, 1234, 5*1024*1024, "some/very/deep/nested/directory/path/here", 60, true)
	if !strings.Contains(line, "\033[") {
		t.Errorf("expected ANSI colors in colored progress line, got %q", line)
	}
	visible := stripANSI(line)
	if w := utf8.RuneCountInString(visible); w >= 60 {
		t.Errorf("visible progress line width = %d, expected < 60: %q", w, visible)
	}
	if !strings.Contains(visible, "50%") || !strings.Contains(visible, "1,234 files") || !strings.Contains(visible, "5.0 MB") {
		t.Errorf("unexpected progress line content: %q", visible)
	}

	// Verify tracker renders and clears line on Stop()
	var pbuf syncBuffer
	dx := NewDirX()
	dx.ShowProgress = true
	dx.ProgressOut = &pbuf
	dx.TermWidth = 70
	dx.dirsQueued.Store(4)
	dx.dirsDone.Store(2)
	dx.filesFound.Store(42)
	dx.bytesFound.Store(2048)
	dx.currentDir.Store("src/pkg")

	pt := dx.startProgress()
	time.Sleep(25 * time.Millisecond)
	pt.Stop()

	raw := pbuf.String()
	if !strings.Contains(raw, "42 files") {
		t.Errorf("expected progress tracker to render frame, got %q", raw)
	}
	if !strings.HasSuffix(raw, "\r\033[K") {
		t.Errorf("expected progress tracker Stop() to clear line with \\r\\033[K, got %q", raw)
	}
}

func TestMultiplePathsAndNoisyMissingPath(t *testing.T) {
	d1 := t.TempDir()
	d2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(d1, "one.go"), []byte("package a"), 0644)
	_ = os.WriteFile(filepath.Join(d2, "two.go"), []byte("package b"), 0644)

	dx := NewDirX()
	if err := dx.GoPaths([]string{d1, d2}); err != nil {
		t.Fatal(err)
	}
	if dx.TotalFiles != 2 || len(dx.sorted) != 1 || dx.sorted[0].count != 2 {
		t.Errorf("GoPaths([d1, d2]): TotalFiles=%d sorted=%+v, want 2 .go files", dx.TotalFiles, dx.sorted)
	}

	// Nonexistent path must return an error noisily
	if err := dx.GoPaths([]string{filepath.Join(d1, "does-not-exist")}); err == nil {
		t.Errorf("expected error for nonexistent root path, got nil")
	}
}

