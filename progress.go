package dirx

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"
)

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func termSizeFd(fd uintptr) (cols int, ok bool) {
	var ws winsize
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		fd,
		uintptr(syscall.TIOCGWINSZ),
		uintptr(unsafe.Pointer(&ws)),
	)
	if errno != 0 {
		return 0, false
	}
	return int(ws.Col), true
}

func isTTYWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	_, isTTY := termSizeFd(f.Fd())
	return isTTY
}

func termWidthOf(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		if cols, ok := termSizeFd(f.Fd()); ok && cols > 0 {
			return cols
		}
	}
	return 0
}

func getColWidth() (int, error) {
	for _, f := range []*os.File{os.Stdout, os.Stderr, os.Stdin} {
		if cols, ok := termSizeFd(f.Fd()); ok && cols > 0 {
			return cols, nil
		}
	}
	return 80, nil
}

type progressTracker struct {
	dx       *DirX
	out      io.Writer
	useColor bool
	stopCh   chan struct{}
	wg       sync.WaitGroup
	drawn    bool
}

func (dx *DirX) startProgress() *progressTracker {
	p := &progressTracker{
		dx:     dx,
		stopCh: make(chan struct{}),
	}
	if !dx.ShowProgress {
		return p
	}
	out := dx.ProgressOut
	initialDelay := 100 * time.Millisecond
	if out == nil {
		if !isTTYWriter(os.Stderr) {
			return p
		}
		out = os.Stderr
	} else if !isTTYWriter(out) {
		// Custom non-TTY writer (e.g. unit test buffer): draw promptly.
		initialDelay = 5 * time.Millisecond
	}

	p.out = out
	p.useColor = dx.shouldUseColor(out)
	p.wg.Add(1)
	go p.loop(initialDelay)
	return p
}

func (p *progressTracker) loop(initialDelay time.Duration) {
	defer p.wg.Done()

	timer := time.NewTimer(initialDelay)
	defer timer.Stop()

	select {
	case <-p.stopCh:
		return
	case <-timer.C:
	}

	ticker := time.NewTicker(60 * time.Millisecond)
	defer ticker.Stop()

	p.render()
	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			p.render()
		}
	}
}

func (p *progressTracker) render() {
	width := p.dx.TermWidth
	if width <= 0 {
		width = termWidthOf(p.out)
	}
	if width <= 0 {
		width = 80
	}
	curDir, _ := p.dx.currentDir.Load().(string)
	line := formatProgressLine(
		p.dx.dirsDone.Load(),
		p.dx.dirsQueued.Load(),
		p.dx.filesFound.Load(),
		p.dx.bytesFound.Load(),
		curDir,
		width,
		p.useColor,
	)
	fmt.Fprintf(p.out, "\r\033[K%s", line)
	p.drawn = true
}

func (p *progressTracker) Stop() {
	if p.out == nil {
		return
	}
	close(p.stopCh)
	p.wg.Wait()
	if p.drawn {
		fmt.Fprint(p.out, "\r\033[K")
	}
}

func formatProgressLine(dirsDone, dirsQueued, files, totalBytes int64, curDir string, width int, useColor bool) string {
	if width < 25 {
		width = 25
	}
	const barCells = 14
	var filled int
	var pct int64
	if dirsQueued > 0 {
		if dirsDone > dirsQueued {
			dirsDone = dirsQueued
		}
		pct = (dirsDone * 100) / dirsQueued
		filled = int((dirsDone * barCells) / dirsQueued)
	}
	if filled > barCells {
		filled = barCells
	}

	filledStr := strings.Repeat("█", filled)
	emptyStr := strings.Repeat("░", barCells-filled)
	bar := "[" + filledStr + emptyStr + "]"
	if useColor {
		bar = "[" + ansiCyan + filledStr + ansiDim + emptyStr + ansiReset + "]"
	}

	statsPart := fmt.Sprintf(" %3d%% | %s files | %s",
		pct,
		printer.Sprint(files),
		formatHumanBytes(totalBytes),
	)

	// Compute visible rune count before adding current directory
	baseVisible := (2 + barCells) + utf8.RuneCountInString(statsPart)
	var dirPart string
	if curDir != "" && width > baseVisible+6 {
		budget := width - 1 - baseVisible - 3 // 3 for " | "
		dirPart = " | " + truncateMiddleOrEnd(curDir, budget)
		if useColor {
			dirPart = ansiDim + dirPart + ansiReset
		}
	}
	return bar + statsPart + dirPart
}

func truncateMiddleOrEnd(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 2 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-2]) + ".."
}

func formatHumanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
