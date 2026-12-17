package dirx

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOldestNewestTimestamps(t *testing.T) {
	tmp := t.TempDir()
	f1 := filepath.Join(tmp, "older.txt")
	f2 := filepath.Join(tmp, "newer.txt")
	if err := os.WriteFile(f1, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("world!"), 0644); err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2020, 1, 15, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2025, 6, 20, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(f1, t1, t1); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(f2, t2, t2); err != nil {
		t.Fatal(err)
	}

	dx := NewDirX()
	if err := dx.Go(tmp); err != nil {
		t.Fatal(err)
	}
	if len(dx.sorted) != 1 {
		t.Fatalf("got %d groups, want 1", len(dx.sorted))
	}
	st := dx.sorted[0]
	if !st.oldest.Equal(t1) {
		t.Errorf("oldest = %v, want %v", st.oldest, t1)
	}
	if !st.newest.Equal(t2) {
		t.Errorf("newest = %v, want %v", st.newest, t2)
	}
}

func TestSmallestLargestAndCombine(t *testing.T) {
	tmp := t.TempDir()
	// Both > 2e6 to expose the hardcoded 2e6 initial smallest bug and inverted combineStats comparisons.
	b1 := bytes.Repeat([]byte("a"), 2_500_000)
	b2 := bytes.Repeat([]byte("b"), 3_500_000)
	if err := os.WriteFile(filepath.Join(tmp, "one.jpg"), b1, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "two.jpeg"), b2, 0644); err != nil {
		t.Fatal(err)
	}

	dx := NewDirX()
	if err := dx.Go(tmp); err != nil {
		t.Fatal(err)
	}
	if len(dx.sorted) != 1 {
		t.Fatalf("got %d groups, want 1", len(dx.sorted))
	}
	st := dx.sorted[0]
	if st.smallest != 2_500_000 {
		t.Errorf("smallest = %d, want 2500000", st.smallest)
	}
	if st.largest != 3_500_000 {
		t.Errorf("largest = %d, want 3500000", st.largest)
	}
}

func TestDepthWithSlashesInRootPath(t *testing.T) {
	tmp := t.TempDir()
	// tmp itself contains slashes (e.g. /tmp/TestDepth.../001)
	if err := os.MkdirAll(filepath.Join(tmp, "sub", "deep"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "root.a"), []byte("1"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "sub", "mid.b"), []byte("12"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "sub", "deep", "leaf.c"), []byte("123"), 0644); err != nil {
		t.Fatal(err)
	}

	dx := NewDirX()
	dx.Recurse = true
	dx.MaxDepth = 2 // root (depth 1) + sub (depth 2), excluding sub/deep (depth 3)
	if err := dx.Go(tmp); err != nil {
		t.Fatal(err)
	}
	if len(dx.sorted) != 2 {
		t.Fatalf("got %d extension groups (%+v), want 2 (.a and .b)", len(dx.sorted), dx.sorted)
	}
}

func TestSkipHiddenMultiDot(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, ".eslintrc.json"), []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, ".hidden.dir"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".hidden.dir", "secret.txt"), []byte("shh"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "visible.json"), []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}

	dx := NewDirX()
	dx.SkipHidden = true
	dx.Recurse = true
	if err := dx.Go(tmp); err != nil {
		t.Fatal(err)
	}
	if len(dx.sorted) != 1 || dx.sorted[0].count != 1 {
		t.Fatalf("expected only 1 visible.json file, got %d groups (first count=%v)", len(dx.sorted), dx.sorted)
	}
}

func TestExtensionlessFilesCounted(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "LICENSE"), []byte("Apache-2.0"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte("package main"), 0644); err != nil {
		t.Fatal(err)
	}

	dx := NewDirX()
	if err := dx.Go(tmp); err != nil {
		t.Fatal(err)
	}
	if len(dx.sorted) != 2 {
		t.Fatalf("got %d groups, want 2 (including extensionless LICENSE)", len(dx.sorted))
	}
}

func TestShowSingleNameRelativePath(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "nested", "unique.xyz"), []byte("hi"), 0644); err != nil {
		t.Fatal(err)
	}

	dx := NewDirX()
	dx.Recurse = true
	dx.ShowSingleName = true
	if err := dx.Go(tmp); err != nil {
		t.Fatal(err)
	}
	if len(dx.sorted) != 1 {
		t.Fatalf("got %d groups, want 1", len(dx.sorted))
	}
	got := dx.formatExt(dx.sorted[0])
	want := filepath.Join("nested", "unique.xyz")
	if got != want {
		t.Errorf("formatExt() = %q, want %q", got, want)
	}
}

func TestFollowLinks(t *testing.T) {
	tmp := t.TempDir()
	realDir := filepath.Join(tmp, "real")
	scanDir := filepath.Join(tmp, "scan")
	if err := os.MkdirAll(realDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(scanDir, 0755); err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("x"), 128)
	targetFile := filepath.Join(realDir, "target.dat")
	if err := os.WriteFile(targetFile, payload, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(scanDir, "linked_dir")); err != nil {
		t.Fatal(err)
	}
	// Also add a symlink loop to verify FollowLinks does not infinite-loop
	if err := os.Symlink(scanDir, filepath.Join(realDir, "loop_back")); err != nil {
		t.Fatal(err)
	}

	dx := NewDirX()
	dx.Recurse = true
	dx.FollowLinks = true
	if err := dx.Go(scanDir); err != nil {
		t.Fatal(err)
	}
	if len(dx.sorted) != 1 || dx.sorted[0].bytes != 128 {
		t.Fatalf("expected 1 group (.dat) with 128 bytes when following links, got %+v", dx.sorted)
	}
}

func TestScanPipedFiles(t *testing.T) {
	tmp := t.TempDir()
	dirWithDot := filepath.Join(tmp, "dir.with.dot")
	if err := os.MkdirAll(dirWithDot, 0755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(tmp, "alpha.go")
	f2 := filepath.Join(dirWithDot, "PLAINFILE")
	if err := os.WriteFile(f1, bytes.Repeat([]byte("g"), 50), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, bytes.Repeat([]byte("p"), 30), 0644); err != nil {
		t.Fatal(err)
	}

	input := strings.Join([]string{f1, f2}, "\n") + "\n"
	dx := NewDirX()
	if err := dx.Scan(bufio.NewScanner(strings.NewReader(input))); err != nil {
		t.Fatal(err)
	}
	dx.Sort()
	if len(dx.sorted) != 2 {
		t.Fatalf("got %d groups (%+v), want 2", len(dx.sorted), dx.sorted)
	}
	var totalBytes int64
	for _, st := range dx.sorted {
		if strings.Contains(st.ext, "/") {
			t.Errorf("extension %q erroneously matched parent directory dot", st.ext)
		}
		totalBytes += st.bytes
	}
	if totalBytes != 80 {
		t.Errorf("totalBytes = %d, want 80", totalBytes)
	}
}
