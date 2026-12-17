package dirx

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/message"
)

const (
	ansiReset     = "\033[0m"
	ansiBold      = "\033[1m"
	ansiDim       = "\033[2m"
	ansiUnderline = "\033[4m"
	ansiRed       = "\033[31m"
	ansiGreen     = "\033[32m"
	ansiYellow    = "\033[33m"
	ansiBlue      = "\033[34m"
	ansiMagenta   = "\033[35m"
	ansiCyan      = "\033[36m"
	ansiBoldRed   = "\033[1;31m"
	ansiBoldGreen = "\033[1;32m"
	ansiBoldCyan  = "\033[1;36m"
)

var printer = message.NewPrinter(message.MatchLanguage("en"))

type colKind int

const (
	colMode colKind = iota
	colOwner
	colGroup
	colDate
	colExt
	colCount
	colBytes
	colAvg
	colFiles
)

type colSpec struct {
	kind       colKind
	header     string
	rightAlign bool
}

type displayRows struct {
	rows         [][]string
	extraLines   [][][]string // optional wrapped lines per row for wide mode
	stats        []*Stats
	specs        []colSpec
	colWidths    []int
	rightAlign   []bool
	sortedColIdx int
}

func (r *displayRows) addRow(cols ...string) {
	if len(r.colWidths) == 0 {
		r.colWidths = make([]int, len(cols))
	}
	row := make([]string, len(cols))
	r.rows = append(r.rows, row)
	for i, col := range cols {
		row[i] = col
		w := utf8.RuneCountInString(col)
		if w > r.colWidths[i] {
			r.colWidths[i] = w
		}
	}
}

func (r *displayRows) getRow(index int) string {
	return r.formatRow(index, false)
}

func (r *displayRows) formatRow(index int, useColor bool) string {
	row := r.rows[index]
	var st *Stats
	if index < len(r.stats) {
		st = r.stats[index]
	}
	cols := make([]string, len(row))
	for i, width := range r.colWidths {
		cellWidth := width
		if i == len(row)-1 && !r.rightAlign[i] {
			cellWidth = 0
		}
		padded := padRunes(row[i], cellWidth, r.rightAlign[i])
		if useColor && i < len(r.specs) {
			padded = colorizeCell(padded, row[i], r.specs[i].kind, st)
		}
		cols[i] = padded
	}
	line := strings.Join(cols, " ")
	if index < len(r.extraLines) && len(r.extraLines[index]) > 0 {
		var sb strings.Builder
		sb.WriteString(line)
		for _, extra := range r.extraLines[index] {
			sb.WriteByte('\n')
			parts := make([]string, len(extra))
			for i, width := range r.colWidths {
				padded := padRunes(extra[i], width, r.rightAlign[i])
				if useColor && extra[i] != "" && i < len(r.specs) {
					padded = colorizeCell(padded, extra[i], r.specs[i].kind, st)
				}
				parts[i] = padded
			}
			sb.WriteString(strings.TrimRight(strings.Join(parts, " "), " "))
		}
		return sb.String()
	}
	return line
}

func (r *displayRows) formatHeader(useColor bool) string {
	cols := make([]string, len(r.specs))
	for i, spec := range r.specs {
		cellWidth := r.colWidths[i]
		if i == len(r.specs)-1 && !r.rightAlign[i] {
			cellWidth = 0
		}
		padded := padRunes(spec.header, cellWidth, r.rightAlign[i])
		if useColor {
			if i == r.sortedColIdx {
				padded = ansiBold + ansiUnderline + ansiCyan + padded + ansiReset
			} else {
				padded = ansiBold + ansiUnderline + padded + ansiReset
			}
		}
		cols[i] = padded
	}
	return strings.Join(cols, " ")
}

// Len returns the number of data rows.
func (r *displayRows) Len() int {
	return len(r.rows)
}

// RightAlign sets right-alignment flags per column.
func (r *displayRows) RightAlign(rightAligns ...bool) {
	r.rightAlign = make([]bool, len(rightAligns))
	copy(r.rightAlign, rightAligns)
}

func padRunes(s string, width int, rightAlign bool) string {
	n := utf8.RuneCountInString(s)
	if n >= width {
		return s
	}
	pad := strings.Repeat(" ", width-n)
	if rightAlign {
		return pad + s
	}
	return s + pad
}

func (dx *DirX) shouldUseColor(w io.Writer) bool {
	switch strings.ToLower(dx.ColorMode) {
	case "always", "yes", "true", "1":
		return true
	case "never", "no", "false", "0", "":
		return false
	case "auto":
		if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
			return false
		}
		return isTTYWriter(w)
	default:
		return false
	}
}

func (dx *DirX) effectiveWidth(w io.Writer) int {
	if dx.TermWidth > 0 {
		return dx.TermWidth
	}
	if cols := termWidthOf(w); cols > 0 {
		return cols
	}
	if dx.effectiveShowFiles() && !dx.Wide {
		if cols := termWidthOf(os.Stderr); cols > 0 {
			return cols
		}
		return 80
	}
	return 0
}

// Print writes formatted output to os.Stdout.
func (dx *DirX) Print() {
	dx.WriteTo(os.Stdout)
}

// WriteTo writes formatted output (including optional header, colors, and totals) to w.
func (dx *DirX) WriteTo(w io.Writer) {
	useColor := dx.shouldUseColor(w)
	width := dx.effectiveWidth(w)
	rows := dx.formatRowsForWidth(width)

	if dx.ShowHeader && rows.Len() > 0 {
		fmt.Fprintln(w, rows.formatHeader(useColor))
	}
	for i := 0; i < rows.Len(); i++ {
		fmt.Fprintln(w, rows.formatRow(i, useColor))
	}
	if dx.ShowTotals {
		fmt.Fprintln(w, dx.formatTotalsLine(useColor))
	}
}

func (dx *DirX) buildColSpecs() ([]colSpec, int) {
	var specs []colSpec
	if dx.GroupMode {
		specs = append(specs, colSpec{kind: colMode, header: "Mode", rightAlign: false})
	}
	if dx.GroupOwner {
		specs = append(specs, colSpec{kind: colOwner, header: "Owner", rightAlign: false})
	}
	if dx.GroupGroup {
		specs = append(specs, colSpec{kind: colGroup, header: "Group", rightAlign: false})
	}
	if dx.GroupDate || dx.ShowDate {
		specs = append(specs, colSpec{kind: colDate, header: "Date", rightAlign: false})
	}
	if dx.effectiveGroupExt() {
		specs = append(specs, colSpec{kind: colExt, header: "Ext", rightAlign: false})
	}
	specs = append(specs,
		colSpec{kind: colCount, header: "Count", rightAlign: true},
		colSpec{kind: colBytes, header: "Bytes", rightAlign: true},
	)
	if dx.ShowAvg {
		specs = append(specs, colSpec{kind: colAvg, header: "Avg", rightAlign: true})
	}
	if dx.effectiveShowFiles() {
		specs = append(specs, colSpec{kind: colFiles, header: "Files", rightAlign: false})
	}

	sortedIdx := -1
	for i, sp := range specs {
		switch {
		case dx.SortByExt && (sp.kind == colExt || sp.kind == colMode || sp.kind == colOwner || sp.kind == colGroup || sp.kind == colDate):
			if sortedIdx == -1 {
				sortedIdx = i
			}
		case dx.SortBySize && sp.kind == colBytes:
			sortedIdx = i
		case !dx.SortByExt && !dx.SortBySize && sp.kind == colCount:
			sortedIdx = i
		}
	}
	return specs, sortedIdx
}

func (dx *DirX) formatRows() displayRows {
	return dx.formatRowsForWidth(dx.TermWidth)
}

func (dx *DirX) formatRowsForWidth(termWidth int) displayRows {
	specs, sortedIdx := dx.buildColSpecs()
	aligns := make([]bool, len(specs))
	extColIdx := -1
	filesColIdx := -1
	for i, sp := range specs {
		aligns[i] = sp.rightAlign
		if sp.kind == colExt {
			extColIdx = i
		}
		if sp.kind == colFiles {
			filesColIdx = i
		}
	}

	rows := displayRows{
		specs:        specs,
		sortedColIdx: sortedIdx,
		stats:        dx.sorted,
		colWidths:    make([]int, len(specs)),
	}
	rows.RightAlign(aligns...)

	if dx.ShowHeader {
		for i, sp := range specs {
			rows.colWidths[i] = utf8.RuneCountInString(sp.header)
		}
	}

	for _, stats := range dx.sorted {
		cols := make([]string, len(specs))
		for i, sp := range specs {
			switch sp.kind {
			case colMode:
				cols[i] = stats.mode
			case colOwner:
				cols[i] = stats.owner
			case colGroup:
				cols[i] = stats.group
			case colDate:
				if stats.date != "" {
					cols[i] = stats.date
				} else if !stats.newest.IsZero() {
					cols[i] = stats.newest.Local().Format("2006-01-02")
				}
			case colExt:
				cols[i] = dx.formatExt(stats)
			case colCount:
				cols[i] = dx.formatCount(stats)
			case colBytes:
				cols[i] = dx.formatSize(stats)
			case colAvg:
				cols[i] = dx.formatAvg(stats)
			case colFiles:
				// Populated in second pass once prefix column widths are known
				cols[i] = ""
			}
		}
		rows.addRow(cols...)
	}

	rows.extraLines = make([][][]string, len(rows.rows))

	// Apply terminal width fitting / wrapping
	if filesColIdx >= 0 {
		prefixWidth := 0
		for i := 0; i < filesColIdx; i++ {
			prefixWidth += rows.colWidths[i] + 1
		}
		budget := 0
		if termWidth > 0 {
			budget = termWidth - prefixWidth
			if budget < 12 {
				budget = 12
			}
		}

		maxFilesWidth := 0
		if dx.ShowHeader {
			maxFilesWidth = utf8.RuneCountInString(specs[filesColIdx].header)
		}
		for rowIdx, st := range dx.sorted {
			lines := formatSampleFiles(st.sampleFiles, st.count, budget, dx.Wide)
			if len(lines) > 0 {
				rows.rows[rowIdx][filesColIdx] = lines[0]
				if w := utf8.RuneCountInString(lines[0]); w > maxFilesWidth {
					maxFilesWidth = w
				}
				if len(lines) > 1 {
					for _, cont := range lines[1:] {
						extra := make([]string, len(specs))
						extra[filesColIdx] = cont
						rows.extraLines[rowIdx] = append(rows.extraLines[rowIdx], extra)
						if w := utf8.RuneCountInString(cont); w > maxFilesWidth {
							maxFilesWidth = w
						}
					}
				}
			}
		}
		rows.colWidths[filesColIdx] = maxFilesWidth
	} else if extColIdx >= 0 && termWidth > 0 {
		otherWidth := 0
		for i := range specs {
			if i != extColIdx {
				otherWidth += rows.colWidths[i] + 1
			}
		}
		budget := termWidth - otherWidth
		if budget < 10 {
			budget = 10
		}
		if rows.colWidths[extColIdx] > budget {
			maxExtW := 0
			if dx.ShowHeader {
				maxExtW = utf8.RuneCountInString(specs[extColIdx].header)
			}
			for rowIdx := range rows.rows {
				cell := rows.rows[rowIdx][extColIdx]
				if dx.Wide {
					lines := wrapCommaList(cell, budget)
					rows.rows[rowIdx][extColIdx] = lines[0]
					if w := utf8.RuneCountInString(lines[0]); w > maxExtW {
						maxExtW = w
					}
					for _, cont := range lines[1:] {
						extra := make([]string, len(specs))
						extra[extColIdx] = cont
						rows.extraLines[rowIdx] = append(rows.extraLines[rowIdx], extra)
						if w := utf8.RuneCountInString(cont); w > maxExtW {
							maxExtW = w
						}
					}
				} else {
					trunc := truncateMiddleOrEnd(cell, budget)
					rows.rows[rowIdx][extColIdx] = trunc
					if w := utf8.RuneCountInString(trunc); w > maxExtW {
						maxExtW = w
					}
				}
			}
			rows.colWidths[extColIdx] = maxExtW
		}
	}

	return rows
}

func formatSampleFiles(samples []string, totalCount int, budget int, wide bool) []string {
	if len(samples) == 0 {
		return nil
	}
	moreBeyondSamples := totalCount > len(samples)

	if budget <= 0 {
		joined := strings.Join(samples, " ")
		if moreBeyondSamples {
			joined += " .."
		}
		return []string{joined}
	}

	if !wide {
		var sb strings.Builder
		used := 0
		for i, name := range samples {
			hasRemaining := (i < len(samples)-1) || moreBeyondSamples
			reserve := 0
			if hasRemaining {
				reserve = 3 // space + ".."
			}
			sep := 0
			if i > 0 {
				sep = 1
			}
			nameLen := utf8.RuneCountInString(name)
			if used+sep+nameLen+reserve <= budget {
				if sep > 0 {
					sb.WriteByte(' ')
				}
				sb.WriteString(name)
				used += sep + nameLen
			} else if i == 0 && !hasRemaining && used+nameLen <= budget {
				sb.WriteString(name)
				used += nameLen
			} else if i == 0 {
				// First filename itself is wider than budget
				sb.WriteString(truncateMiddleOrEnd(name, budget))
				return []string{sb.String()}
			} else {
				sb.WriteString(" ..")
				return []string{sb.String()}
			}
		}
		if moreBeyondSamples {
			if used+3 <= budget {
				sb.WriteString(" ..")
			}
		}
		return []string{sb.String()}
	}

	// Wide mode: wrap across multiple lines within budget
	var lines []string
	var cur strings.Builder
	curLen := 0
	all := make([]string, len(samples))
	copy(all, samples)
	if moreBeyondSamples {
		all = append(all, "..")
	}
	for _, tok := range all {
		tLen := utf8.RuneCountInString(tok)
		if curLen == 0 {
			if tLen > budget {
				cur.WriteString(truncateMiddleOrEnd(tok, budget))
				lines = append(lines, cur.String())
				cur.Reset()
			} else {
				cur.WriteString(tok)
				curLen = tLen
			}
			continue
		}
		if curLen+1+tLen <= budget {
			cur.WriteByte(' ')
			cur.WriteString(tok)
			curLen += 1 + tLen
		} else {
			lines = append(lines, cur.String())
			cur.Reset()
			if tLen > budget {
				cur.WriteString(truncateMiddleOrEnd(tok, budget))
				lines = append(lines, cur.String())
				cur.Reset()
				curLen = 0
			} else {
				cur.WriteString(tok)
				curLen = tLen
			}
		}
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

func wrapCommaList(s string, budget int) []string {
	parts := strings.Split(s, ", ")
	if len(parts) <= 1 {
		return []string{truncateMiddleOrEnd(s, budget)}
	}
	var lines []string
	var cur strings.Builder
	curLen := 0
	for i, part := range parts {
		token := part
		if i < len(parts)-1 {
			token += ","
		}
		tLen := utf8.RuneCountInString(token)
		if curLen == 0 {
			cur.WriteString(token)
			curLen = tLen
			continue
		}
		if curLen+1+tLen <= budget {
			cur.WriteByte(' ')
			cur.WriteString(token)
			curLen += 1 + tLen
		} else {
			lines = append(lines, cur.String())
			cur.Reset()
			cur.WriteString(token)
			curLen = tLen
		}
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

func (dx *DirX) formatTotalsLine(useColor bool) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("%s files", dx.formatInt64(int64(dx.TotalFiles))))
	parts = append(parts, fmt.Sprintf("%s groups", dx.formatInt64(int64(len(dx.sorted)))))
	parts = append(parts, fmt.Sprintf("%s bytes (%s)", dx.formatInt64(dx.TotalBytes), formatHumanBytes(dx.TotalBytes)))
	if dx.ShowAvg && dx.TotalFiles > 0 {
		parts = append(parts, fmt.Sprintf("%s avg", dx.formatInt64(dx.TotalBytes/int64(dx.TotalFiles))))
	}
	if dx.TotalDirs > 0 {
		parts = append(parts, fmt.Sprintf("%s dirs", dx.formatInt64(int64(dx.TotalDirs))))
	}
	if dx.TotalHidden > 0 {
		parts = append(parts, fmt.Sprintf("%s hidden skipped", dx.formatInt64(int64(dx.TotalHidden))))
	}
	line := strings.Join(parts, ", ")
	if useColor {
		return ansiBold + line + ansiReset
	}
	return line
}

func (dx *DirX) formatInt64(n int64) string {
	if dx.NoCommas {
		return fmt.Sprintf("%d", n)
	}
	return printer.Sprint(n)
}

func (dx *DirX) formatCount(stats *Stats) string {
	return dx.formatInt64(int64(stats.count))
}

func (dx *DirX) formatSmallest(stats *Stats) string {
	return dx.formatInt64(stats.smallest)
}

func (dx *DirX) formatLargest(stats *Stats) string {
	return dx.formatInt64(stats.largest)
}

func (dx *DirX) formatSize(stats *Stats) string {
	return dx.formatInt64(stats.bytes)
}

func (dx *DirX) formatAvg(stats *Stats) string {
	if stats.count == 0 {
		return "0"
	}
	return dx.formatInt64(stats.bytes / int64(stats.count))
}

func (dx *DirX) formatExt(stats *Stats) string {
	if dx.ShowSingleName && stats.count == 1 && stats.firstFile != "" {
		return stats.firstFile
	}
	if len(stats.exts) > 0 {
		formatted := make([]string, len(stats.exts))
		for i, e := range stats.exts {
			formatted[i] = formatSingleExtToken(e)
		}
		return strings.Join(formatted, ", ")
	}
	return formatSingleExtToken(stats.ext)
}

func formatSingleExtToken(ext string) string {
	if ext == "" {
		return "(no ext)"
	}
	if ext == "Makefile" || ext == "Makefiles" {
		return ext
	}
	return "." + ext
}

var (
	codeExts = map[string]bool{
		"go": true, "c": true, "cpp": true, "py": true, "pyx": true, "js": true,
		"ts": true, "rs": true, "java": true, "kt": true, "rb": true, "sh": true,
		"pl": true, "php": true, "hs": true, "ml": true, "ex": true, "erl": true,
		"clj": true, "lisp": true, "mak": true, "asm": true, "v": true, "vhdl": true,
		"tf": true, "sql": true, "r": true, "tcl": true, "lua": true, "zig": true,
	}
	mediaExts = map[string]bool{
		"jpeg": true, "png": true, "gif": true, "webp": true, "svg": true,
		"tiff": true, "raw": true, "bmp": true, "heif": true, "jp2": true,
		"ico": true, "mp4": true, "mpeg": true, "mov": true, "mts": true,
		"ogg": true, "flv": true, "mkv": true, "webm": true, "avi": true,
		"mp3": true, "flac": true, "wav": true, "m4a": true, "aac": true,
	}
	archiveExts = map[string]bool{
		"zip": true, "gz": true, "tgz": true, "tar": true, "bz2": true,
		"xz": true, "zst": true, "7z": true, "rar": true, "deb": true,
		"rpm": true, "iso": true, "dmg": true, "exe": true, "so": true,
		"dll": true, "a": true, "o": true, "apk": true, "jar": true,
	}
	docExts = map[string]bool{
		"markdown": true, "txt": true, "pdf": true, "html": true, "css": true,
		"sass": true, "json": true, "yaml": true, "xml": true, "toml": true,
		"csv": true, "tex": true, "asciidoc": true, "doc": true, "docx": true,
		"rtf": true, "epub": true,
	}
)

func colorizeCell(padded, raw string, kind colKind, st *Stats) string {
	switch kind {
	case colMode:
		return colorizeUnixMode(padded, raw)
	case colOwner:
		return ansiYellow + padded + ansiReset
	case colGroup:
		return ansiMagenta + padded + ansiReset
	case colDate:
		return ansiCyan + padded + ansiReset
	case colExt:
		if raw == "(no ext)" {
			return ansiDim + padded + ansiReset
		}
		canon := ""
		if st != nil {
			baseExt := st.ext
			if len(st.exts) > 0 {
				baseExt = st.exts[0]
			}
			canon = strings.ToLower(baseExt)
			for k, list := range fileTypes {
				for _, item := range list {
					if strings.EqualFold(item, baseExt) {
						canon = k
						break
					}
				}
			}
		}
		switch {
		case codeExts[canon]:
			return ansiGreen + padded + ansiReset
		case mediaExts[canon]:
			return ansiMagenta + padded + ansiReset
		case archiveExts[canon]:
			return ansiRed + padded + ansiReset
		case docExts[canon]:
			return ansiCyan + padded + ansiReset
		default:
			return ansiBold + padded + ansiReset
		}
	case colCount:
		return ansiBoldCyan + padded + ansiReset
	case colBytes:
		if st != nil {
			switch {
			case st.bytes >= 100*1024*1024:
				return ansiBoldRed + padded + ansiReset
			case st.bytes >= 1024*1024:
				return ansiYellow + padded + ansiReset
			}
		}
		return padded
	case colAvg:
		return ansiDim + padded + ansiReset
	case colFiles:
		return colorizeSampleFiles(padded)
	default:
		return padded
	}
}

func colorizeUnixMode(padded, raw string) string {
	if raw == "" {
		return padded
	}
	var sb strings.Builder
	for i, ch := range raw {
		switch {
		case i == 0 && ch == 'd':
			sb.WriteString(ansiBlue + ansiBold + "d" + ansiReset)
		case i == 0 && ch == 'l':
			sb.WriteString(ansiCyan + "l" + ansiReset)
		case ch == 'r':
			sb.WriteString(ansiYellow + "r" + ansiReset)
		case ch == 'w':
			sb.WriteString(ansiRed + "w" + ansiReset)
		case ch == 'x' || ch == 's' || ch == 't':
			sb.WriteString(ansiBoldGreen + string(ch) + ansiReset)
		case ch == '-':
			sb.WriteString(ansiDim + "-" + ansiReset)
		default:
			sb.WriteRune(ch)
		}
	}
	// Preserve trailing padding spaces after raw mode string
	rawLen := utf8.RuneCountInString(raw)
	padLen := utf8.RuneCountInString(padded)
	if padLen > rawLen {
		sb.WriteString(strings.Repeat(" ", padLen-rawLen))
	}
	return sb.String()
}

func colorizeSampleFiles(padded string) string {
	tokens := strings.Split(padded, " ")
	for i, tok := range tokens {
		switch {
		case tok == "":
			continue
		case tok == "..":
			tokens[i] = ansiDim + ".." + ansiReset
		case strings.HasSuffix(tok, "*"):
			tokens[i] = ansiBoldGreen + tok + ansiReset
		}
	}
	return strings.Join(tokens, " ")
}
