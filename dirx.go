package dirx

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const maxSampleFiles = 64

type devIno struct {
	dev uint64
	ino uint64
}

// groupKey uniquely identifies an aggregation bucket before/after extension merging.
type groupKey struct {
	mode  string
	owner string
	group string
	date  string
	ext   string
}

// DirX is the main structure to perform DirX operations.
type DirX struct {
	SkipHidden     bool
	FollowLinks    bool
	ShowSingleName bool
	MaxDepth       int
	Recurse        bool
	SortBySize     bool
	SortByExt      bool
	NoCommas       bool

	// Unix metadata grouping options (inspired by dirm)
	GroupExt   bool
	GroupMode  bool
	GroupOwner bool
	GroupGroup bool
	GroupDate  bool

	// Output and formatting options
	ShowAvg      bool
	ShowDate     bool
	ShowFiles    bool
	Wide         bool
	ShowHeader   bool
	ShowTotals   bool
	ColorMode    string // "auto", "always", "never"
	TermWidth    int    // 0 means auto-detect from terminal
	ShowProgress bool
	ProgressOut  io.Writer

	// Summary counters
	TotalFiles  int
	TotalBytes  int64
	TotalDirs   int
	TotalHidden int

	fileChan      chan File
	gatherFilesWg *sync.WaitGroup
	fileWg        *sync.WaitGroup
	readSem       chan struct{}

	visitedMu   sync.Mutex
	visitedDirs map[devIno]struct{}

	uidCache map[uint32]string
	gidCache map[uint32]string

	stats        map[groupKey]*Stats
	sorted       []*Stats
	extensionMap map[string]string

	// Live progress and thread-safe counters
	dirsQueued  atomic.Int64
	dirsDone    atomic.Int64
	filesFound  atomic.Int64
	bytesFound  atomic.Int64
	dirsTotal   atomic.Int64
	hiddenTotal atomic.Int64
	currentDir  atomic.Value
}

// Dir tracks a directory to scan along with its relative path and depth from the scan root.
type Dir struct {
	dirname string
	relDir  string
	depth   int
}

// File holds discovered file metadata.
type File struct {
	filename string
	size     int64
	time     time.Time
	mode     os.FileMode
	uid      uint32
	gid      uint32
	hasMeta  bool
	isExec   bool
}

// Stats keeps track of statistics for a grouped bucket of files.
type Stats struct {
	ext         string
	exts        []string
	mode        string
	owner       string
	group       string
	date        string
	firstFile   string
	sampleFiles []string
	hasExec     bool
	count       int
	bytes       int64
	smallest    int64
	largest     int64
	oldest      time.Time
	newest      time.Time
}

// NewDirX creates a new empty DirX object.
func NewDirX() *DirX {
	dx := &DirX{}
	dx.resetState()
	return dx
}

func (dx *DirX) resetState() {
	dx.fileChan = make(chan File, 256)
	dx.gatherFilesWg = &sync.WaitGroup{}
	dx.fileWg = &sync.WaitGroup{}
	dx.readSem = make(chan struct{}, 32)
	dx.visitedDirs = make(map[devIno]struct{})
	dx.uidCache = make(map[uint32]string)
	dx.gidCache = make(map[uint32]string)
	dx.stats = make(map[groupKey]*Stats)
	dx.sorted = nil
	dx.TotalFiles = 0
	dx.TotalBytes = 0
	dx.TotalDirs = 0
	dx.TotalHidden = 0
	dx.dirsQueued.Store(0)
	dx.dirsDone.Store(0)
	dx.filesFound.Store(0)
	dx.bytesFound.Store(0)
	dx.dirsTotal.Store(0)
	dx.hiddenTotal.Store(0)
	dx.currentDir.Store("")
}

func (dx *DirX) effectiveGroupExt() bool {
	if dx.GroupExt {
		return true
	}
	return !dx.GroupMode && !dx.GroupOwner && !dx.GroupGroup && !dx.GroupDate
}

func (dx *DirX) effectiveShowFiles() bool {
	return dx.ShowFiles || !dx.effectiveGroupExt()
}

func (dx *DirX) needsUnixMeta() bool {
	return dx.GroupMode || dx.GroupOwner || dx.GroupGroup || dx.GroupDate || dx.ShowDate
}

// Scan gets filenames from a scanner (such as piped stdin).
func (dx *DirX) Scan(scanner *bufio.Scanner) error {
	dx.resetState()
	var err error
	dx.extensionMap, err = dx.makeExtensionMap()
	if err != nil {
		return err
	}

	prog := dx.startProgress()
	defer prog.Stop()

	dx.gatherFilesWg.Add(1)
	go dx.gatherFiles(dx.fileChan)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		base := filepath.Base(line)
		if dx.SkipHidden && isHiddenPath(line) {
			dx.hiddenTotal.Add(1)
			continue
		}
		dx.currentDir.Store(filepath.Dir(line))

		info, statErr := dx.statPath(line)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) && !dx.needsUnixMeta() {
				dx.filesFound.Add(1)
				dx.fileChan <- File{filename: line}
				continue
			}
			close(dx.fileChan)
			dx.gatherFilesWg.Wait()
			return fmt.Errorf("stat %q: %w", line, statErr)
		}
		if info.IsDir() {
			dx.dirsTotal.Add(1)
			continue
		}
		if !dx.FollowLinks && info.Mode()&os.ModeSymlink != 0 {
			// Skip symlinks pointing to directories when not following links.
			if targetInfo, tErr := os.Stat(line); tErr == nil && targetInfo.IsDir() {
				continue
			}
		}
		f := fileFromInfo(line, base, info)
		dx.filesFound.Add(1)
		dx.bytesFound.Add(f.size)
		dx.fileChan <- f
	}
	if err := scanner.Err(); err != nil {
		close(dx.fileChan)
		dx.gatherFilesWg.Wait()
		return err
	}

	close(dx.fileChan)
	dx.gatherFilesWg.Wait()

	dx.finalizeStats()
	return nil
}

// Go starts the operation from a single root path.
func (dx *DirX) Go(root string) error {
	return dx.GoPaths([]string{root})
}

// GoPaths starts the operation across one or more root paths.
func (dx *DirX) GoPaths(roots []string) error {
	if len(roots) == 0 {
		roots = []string{"."}
	}
	dx.resetState()

	var err error
	dx.extensionMap, err = dx.makeExtensionMap()
	if err != nil {
		return err
	}

	// Validate all root paths noisily before launching workers.
	type rootTarget struct {
		path string
		info os.FileInfo
	}
	targets := make([]rootTarget, 0, len(roots))
	for _, r := range roots {
		info, statErr := os.Stat(r)
		if statErr != nil {
			return statErr
		}
		targets = append(targets, rootTarget{path: r, info: info})
	}

	prog := dx.startProgress()
	defer prog.Stop()

	dx.gatherFilesWg.Add(1)
	go dx.gatherFiles(dx.fileChan)

	multiRoot := len(targets) > 1
	for _, t := range targets {
		if !t.info.IsDir() {
			f := fileFromInfo(t.path, filepath.Base(t.path), t.info)
			dx.filesFound.Add(1)
			dx.bytesFound.Add(f.size)
			dx.fileChan <- f
			continue
		}
		dx.markVisited(t.info)
		relRoot := ""
		if multiRoot {
			relRoot = filepath.Clean(t.path)
		}
		dx.dirsQueued.Add(1)
		dx.fileWg.Add(1)
		go dx.oneDir(Dir{dirname: t.path, relDir: relRoot, depth: 0})
	}

	dx.fileWg.Wait()
	close(dx.fileChan)
	dx.gatherFilesWg.Wait()

	dx.finalizeStats()
	return nil
}

func (dx *DirX) statPath(p string) (os.FileInfo, error) {
	if dx.FollowLinks {
		return os.Stat(p)
	}
	return os.Lstat(p)
}

func (dx *DirX) markVisited(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	key := devIno{dev: uint64(st.Dev), ino: st.Ino}
	dx.visitedMu.Lock()
	defer dx.visitedMu.Unlock()
	if _, seen := dx.visitedDirs[key]; seen {
		return false
	}
	dx.visitedDirs[key] = struct{}{}
	return true
}

func fileFromInfo(relPath, _ string, info os.FileInfo) File {
	f := File{
		filename: relPath,
		size:     info.Size(),
		time:     info.ModTime(),
		mode:     info.Mode(),
		hasMeta:  true,
		isExec:   info.Mode().IsRegular() && (info.Mode().Perm()&0111 != 0),
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		f.uid = st.Uid
		f.gid = st.Gid
	}
	return f
}

func (dx *DirX) finalizeStats() {
	if dx.effectiveGroupExt() {
		dx.stats = dx.combineSimilar()
	}
	dx.sorted = dx.toArray()
	dx.TotalFiles = 0
	dx.TotalBytes = 0
	dx.TotalDirs = int(dx.dirsTotal.Load())
	dx.TotalHidden = int(dx.hiddenTotal.Load())
	for _, st := range dx.sorted {
		sort.Strings(st.sampleFiles)
		dx.TotalFiles += st.count
		dx.TotalBytes += st.bytes
	}
}

func (dx *DirX) toArray() []*Stats {
	ret := make([]*Stats, 0, len(dx.stats))
	for _, stats := range dx.stats {
		ret = append(ret, stats)
	}
	return ret
}

// combineSimilar merges related extensions like .jpg, .jpeg, and .JPG within the same metadata bucket.
func (dx *DirX) combineSimilar() map[groupKey]*Stats {
	type bucketKey struct {
		mode  string
		owner string
		group string
		date  string
		canon string
	}

	buckets := make(map[bucketKey][]*Stats, len(dx.stats))
	for k, stat := range dx.stats {
		canon := dx.mapExt(k.ext)
		bk := bucketKey{
			mode:  k.mode,
			owner: k.owner,
			group: k.group,
			date:  k.date,
			canon: canon,
		}
		buckets[bk] = append(buckets[bk], stat)
	}

	m := make(map[groupKey]*Stats, len(buckets))
	for bk, list := range buckets {
		sort.Slice(list, func(i, j int) bool {
			li, lj := strings.ToLower(list[i].ext), strings.ToLower(list[j].ext)
			if li == lj {
				return list[i].ext < list[j].ext
			}
			return li < lj
		})

		var combined *Stats
		exts := make([]string, 0, len(list))
		for _, st := range list {
			exts = append(exts, st.ext)
			combined = combined.combineStats(st)
		}
		combined.exts = exts
		combined.ext = strings.Join(exts, ", ")

		gk := groupKey{
			mode:  bk.mode,
			owner: bk.owner,
			group: bk.group,
			date:  bk.date,
			ext:   combined.ext,
		}
		m[gk] = combined
	}
	return m
}

// fileTypes taken from The Silver Searcher (ag) plus common image/video formats.
var fileTypes = map[string][]string{
	"as":       {"as", "mxml"}, // actionscript
	"ada":      {"ada", "adb", "ads"},
	"asciidoc": {"adoc", "ad", "asc", "asciidoc"},
	"apl":      {"apl"},
	"asm":      {"asm", "s"},
	"asp":      {"asp", "aspx", "asax", "ashx", "ascx", "asmx"},
	"bat":      {"bat", "cmd"},                       // batch
	"bb":       {"bb", "bbappend", "bbclass", "inc"}, // bitbake
	"c":        {"c", "h", "xs"},
	"cfc":      {"cfc", "cfm", "cfml"},                 // cfmx
	"clj":      {"clj", "cljs", "cljc", "cljx", "edn"}, // clojure
	"coffee":   {"coffee", "cjsx"},
	"coq":      {"coq", "g"},
	"cpp":      {"cpp", "cc", "C", "cxx", "m", "hpp", "hh", "H", "hxx", "tpp"},
	"cr":       {"cr", "ecr"},                                                                                  // crystal
	"pyx":      {"pyx", "pxd", "pxi"},                                                                          // cython
	"pas":      {"pas", "int", "dfm", "nfm", "dof", "dpk", "dpr", "dproj", "groupproj", "bdsgroup", "bdsproj"}, // delphi
	"d":        {"d", "di"},                                                                                    // dlang
	"dot":      {"dot", "gv"},
	"dts":      {"dts", "dtsi"},
	"ebuild":   {"ebuild", "eclass"},
	"ex":       {"ex", "eex", "exs"},                                                      // elixir
	"erl":      {"erl", "hrl"},                                                            // erlang
	"f":        {"f", "F", "f77", "f90", "F90", "f95", "f03", "for", "ftn", "fpp", "FPP"}, // fortran
	"fs":       {"fs", "fsi", "fsx"},                                                      // fsharp
	"po":       {"po", "pot", "mo"},                                                       // gettext
	"vert":     {"vert", "tesc", "tese", "geom", "frag", "comp"},                          // glsl
	"groovy":   {"groovy", "gtmpl", "gpp", "grunit", "gradle"},
	"hs":       {"hs", "hsig", "lhs"}, // haskell
	"html":     {"htm", "html", "shtml", "xhtml"},
	"idr":      {"idr", "ipkg", "lidr"}, // idris
	"java":     {"java", "properties"},
	"js":       {"es6", "js", "jsx", "vue"},
	"json":     {"json"},
	"jsp":      {"jsp", "jspx", "jhtm", "jhtml", "jspf", "tag", "tagf"},
	"lisp":     {"lisp", "lsp"},
	"mak":      {"Makefiles", "Makefile", "mk", "mak"},
	"markdown": {"markdown", "mdown", "mdwn", "mkdn", "mkd", "md"},
	"mas":      {"mas", "mhtml", "mpl", "mtxt"},           // mason
	"asa":      {"asa", "rsa"},                            // naccess
	"ml":       {"ml", "mli", "mll", "mly"},               // ocaml
	"pir":      {"pir", "pasm", "pmc", "ops", "pg", "tg"}, // parrot
	"pl":       {"pl", "pm", "pm6", "t"},                  // perl
	"php":      {"php", "phpt", "php3", "php4", "php5", "phtml"},
	"pike":     {"pike", "pmod"},
	"pt":       {"pt", "cpt", "metadata", "cpy", "zcml"}, // plone
	"r":        {"r", "R", "Rmd", "Rnw", "Rtex", "Rrst"},
	"rb":       {"rb", "rhtml", "rjs", "rxml", "erb", "rake", "spec"}, // ruby
	"sass":     {"sass", "scss"},
	"sh":       {"sh", "bash", "csh", "tcsh", "ksh", "zsh", "fish"}, // shell
	"sml":      {"sml", "fun", "mlb", "sig"},
	"ado":      {"do", "ado"}, // stata
	"tcl":      {"tcl", "itcl", "itk"},
	"tf":       {"tf", "tfvars"}, // terraform
	"tex":      {"tex", "sty"},
	"tt":       {"tt", "tt2", "ttml"},
	"ts":       {"ts", "tsx"},
	"vala":     {"vala", "vapi"},
	"vb":       {"bas", "frm", "vb", "resx"},
	"vm":       {"vm", "vtl", "vsl"},     // velocity
	"v":        {"v", "vh", "sv", "svh"}, // verilog
	"vhdl":     {"vhd", "vhdl"},
	"wxi":      {"wxi", "wxs"}, // wix
	"xml":      {"xml", "dtd", "xsl", "xslt", "xsd", "ent", "tld", "plist", "wsdl"},
	"yaml":     {"yaml", "yml"},
	"zeek":     {"zeek", "bro", "bif"},
	// Images (wiki)
	"jpeg": {"jpg", "jpeg", "jpe", "jif", "jfif", "jfi"},
	"tiff": {"tiff", "tif"},
	"raw":  {"raw", "arw", "cr2", "nrw", "k25"},
	"bmp":  {"bmp", "dib"},
	"heif": {"heif", "heic"},
	"indd": {"ind", "indd", "indt"},
	"jp2":  {"jp2", "j2k", "jpf", "jpx", "jpm", "mj2"},
	"svg":  {"svg", "svgz"},
	// Video (Internet)
	"ogg":  {"ogv", "ogg"},
	"mts":  {"mts", "m2ts"},
	"mov":  {"mov", "qt"},
	"mp4":  {"mp4", "m4p", "m4v"},
	"mpeg": {"mpg", "mp2", "mpeg", "mpe", "mpv"},
	"flv":  {"flv", "f4v", "f4p", "f4a", "f4b"}, // flash
}

// makeExtensionMap makes a map of multiple extensions to one canonical extension.
func (dx *DirX) makeExtensionMap() (map[string]string, error) {
	m := map[string]string{}
	for k, types := range fileTypes {
		found := false
		for _, v := range types {
			if v == k {
				found = true
				break
			}
		}
		if !found {
			return m, fmt.Errorf("did not find key in values %q {%v}", k, types)
		}
		for _, v := range types {
			x, ok := m[v]
			if ok {
				return m, fmt.Errorf("found duplicate value %q to key %q at %q: {%v}", v, x, k, types)
			}
			m[v] = k
		}
	}
	return m, nil
}

func (dx *DirX) mapExt(ext string) string {
	if ext == "" {
		return ""
	}
	if to, ok := dx.extensionMap[ext]; ok {
		return to
	}
	lower := strings.ToLower(ext)
	if to, ok := dx.extensionMap[lower]; ok {
		return to
	}
	return lower
}

func (dx *DirX) extractExt(filename string) string {
	base := filepath.Base(filename)
	if dx.extensionMap != nil {
		if _, ok := dx.extensionMap[base]; ok {
			return base
		}
	}
	trimmed := strings.TrimPrefix(base, ".")
	idx := strings.LastIndexByte(trimmed, '.')
	if idx <= 0 || idx == len(trimmed)-1 {
		return ""
	}
	return trimmed[idx+1:]
}

// Sort sorts the values with the configured sort criteria.
func (dx *DirX) Sort() {
	sort.Slice(dx.sorted, func(i, j int) bool {
		return dx.Less(dx.sorted[i], dx.sorted[j])
	})
}

// Less returns true if a should appear before b.
func (dx *DirX) Less(a, b *Stats) bool {
	if dx.SortByExt {
		return dx.compareKeys(a, b)
	}
	if dx.SortBySize {
		if a.bytes != b.bytes {
			return a.bytes > b.bytes
		}
		if a.count != b.count {
			return a.count > b.count
		}
		return dx.compareKeys(a, b)
	}
	if a.count != b.count {
		return a.count > b.count
	}
	if a.bytes != b.bytes {
		return a.bytes > b.bytes
	}
	return dx.compareKeys(a, b)
}

func (dx *DirX) compareKeys(a, b *Stats) bool {
	if a.date != b.date {
		return a.date < b.date
	}
	if a.mode != b.mode {
		return a.mode < b.mode
	}
	if a.owner != b.owner {
		return a.owner < b.owner
	}
	if a.group != b.group {
		return a.group < b.group
	}
	return strings.ToLower(a.ext) < strings.ToLower(b.ext)
}

func (dx *DirX) lookupOwner(uid uint32) string {
	if name, ok := dx.uidCache[uid]; ok {
		return name
	}
	idStr := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(idStr); err == nil && u.Username != "" {
		dx.uidCache[uid] = u.Username
		return u.Username
	}
	dx.uidCache[uid] = idStr
	return idStr
}

func (dx *DirX) lookupGroup(gid uint32) string {
	if name, ok := dx.gidCache[gid]; ok {
		return name
	}
	idStr := strconv.FormatUint(uint64(gid), 10)
	if g, err := user.LookupGroupId(idStr); err == nil && g.Name != "" {
		dx.gidCache[gid] = g.Name
		return g.Name
	}
	dx.gidCache[gid] = idStr
	return idStr
}

func formatUnixMode(mode os.FileMode) string {
	var buf [10]byte
	switch {
	case mode.IsDir():
		buf[0] = 'd'
	case mode&os.ModeSymlink != 0:
		buf[0] = 'l'
	case mode&os.ModeNamedPipe != 0:
		buf[0] = 'p'
	case mode&os.ModeSocket != 0:
		buf[0] = 's'
	case mode&os.ModeDevice != 0:
		if mode&os.ModeCharDevice != 0 {
			buf[0] = 'c'
		} else {
			buf[0] = 'b'
		}
	default:
		buf[0] = '-'
	}

	const rwx = "rwxrwxrwx"
	perm := mode.Perm()
	for i := 0; i < 9; i++ {
		if perm&(1<<uint(8-i)) != 0 {
			buf[1+i] = rwx[i]
		} else {
			buf[1+i] = '-'
		}
	}
	if mode&os.ModeSetuid != 0 {
		if buf[3] == 'x' {
			buf[3] = 's'
		} else {
			buf[3] = 'S'
		}
	}
	if mode&os.ModeSetgid != 0 {
		if buf[6] == 'x' {
			buf[6] = 's'
		} else {
			buf[6] = 'S'
		}
	}
	if mode&os.ModeSticky != 0 {
		if buf[9] == 'x' {
			buf[9] = 't'
		} else {
			buf[9] = 'T'
		}
	}
	return string(buf[:])
}

// gatherFiles runs in a single aggregator goroutine and collects statistics from fileChan.
func (dx *DirX) gatherFiles(fileChan chan File) {
	defer dx.gatherFilesWg.Done()

	groupExt := dx.effectiveGroupExt()
	sampleCap := maxSampleFiles
	if dx.Wide {
		sampleCap = 4096
	}

	for f := range fileChan {
		var gk groupKey
		if groupExt {
			gk.ext = dx.extractExt(f.filename)
		}
		if dx.GroupMode && f.hasMeta {
			gk.mode = formatUnixMode(f.mode)
		}
		if dx.GroupOwner && f.hasMeta {
			gk.owner = dx.lookupOwner(f.uid)
		}
		if dx.GroupGroup && f.hasMeta {
			gk.group = dx.lookupGroup(f.gid)
		}
		if dx.GroupDate && !f.time.IsZero() {
			gk.date = f.time.Local().Format("2006-01-02")
		}

		sampleName := f.filename
		if f.isExec {
			sampleName += "*"
		}

		stats, ok := dx.stats[gk]
		if !ok {
			stats = &Stats{
				ext:       gk.ext,
				mode:      gk.mode,
				owner:     gk.owner,
				group:     gk.group,
				date:      gk.date,
				firstFile: f.filename,
				smallest:  f.size,
				largest:   f.size,
				oldest:    f.time,
				newest:    f.time,
			}
			dx.stats[gk] = stats
		}

		stats.count++
		stats.bytes += f.size
		if f.isExec {
			stats.hasExec = true
		}
		if len(stats.sampleFiles) < sampleCap {
			stats.sampleFiles = append(stats.sampleFiles, sampleName)
		}
		if f.size < stats.smallest {
			stats.smallest = f.size
		}
		if f.size > stats.largest {
			stats.largest = f.size
		}
		if !f.time.IsZero() {
			if stats.oldest.IsZero() || f.time.Before(stats.oldest) {
				stats.oldest = f.time
			}
			if stats.newest.IsZero() || f.time.After(stats.newest) {
				stats.newest = f.time
			}
		}
	}
}

func (s *Stats) combineStats(stat *Stats) *Stats {
	if s == nil {
		cpSamples := make([]string, len(stat.sampleFiles))
		copy(cpSamples, stat.sampleFiles)
		return &Stats{
			ext:         stat.ext,
			mode:        stat.mode,
			owner:       stat.owner,
			group:       stat.group,
			date:        stat.date,
			firstFile:   stat.firstFile,
			sampleFiles: cpSamples,
			hasExec:     stat.hasExec,
			count:       stat.count,
			bytes:       stat.bytes,
			smallest:    stat.smallest,
			largest:     stat.largest,
			oldest:      stat.oldest,
			newest:      stat.newest,
		}
	}
	s.count += stat.count
	s.bytes += stat.bytes
	s.hasExec = s.hasExec || stat.hasExec
	for _, sf := range stat.sampleFiles {
		if len(s.sampleFiles) >= 4096 {
			break
		}
		s.sampleFiles = append(s.sampleFiles, sf)
	}
	if stat.smallest < s.smallest {
		s.smallest = stat.smallest
	}
	if stat.largest > s.largest {
		s.largest = stat.largest
	}
	if !stat.oldest.IsZero() && (s.oldest.IsZero() || stat.oldest.Before(s.oldest)) {
		s.oldest = stat.oldest
	}
	if !stat.newest.IsZero() && (s.newest.IsZero() || stat.newest.After(s.newest)) {
		s.newest = stat.newest
	}
	return s
}

// oneDir reads a single directory using a bounded semaphore and spawns workers for subdirectories.
func (dx *DirX) oneDir(dir Dir) {
	defer func() {
		dx.dirsDone.Add(1)
		dx.fileWg.Done()
	}()

	if dir.relDir != "" {
		dx.currentDir.Store(dir.relDir)
	} else {
		dx.currentDir.Store(dir.dirname)
	}

	dx.readSem <- struct{}{}
	entries, err := os.ReadDir(dir.dirname)
	<-dx.readSem

	if err != nil {
		if !errors.Is(err, os.ErrPermission) {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		}
		return
	}

	for _, entry := range entries {
		name := entry.Name()
		if dx.SkipHidden && isHiddenName(name) {
			dx.hiddenTotal.Add(1)
			continue
		}

		fullPath := filepath.Join(dir.dirname, name)
		relPath := name
		if dir.relDir != "" {
			relPath = filepath.Join(dir.relDir, name)
		}

		isSymlink := entry.Type()&os.ModeSymlink != 0
		var info os.FileInfo
		var isDir bool

		if isSymlink {
			if dx.FollowLinks {
				var statErr error
				info, statErr = os.Stat(fullPath)
				if statErr != nil {
					// Broken symlink; report non-permission/non-missing or skip dangling link.
					if !errors.Is(statErr, os.ErrNotExist) && !errors.Is(statErr, os.ErrPermission) {
						fmt.Fprintf(os.Stderr, "Error: %v\n", statErr)
					}
					continue
				}
				isDir = info.IsDir()
			} else {
				// When not following symlinks, ignore symlinks to directories.
				if targetInfo, tErr := os.Stat(fullPath); tErr == nil && targetInfo.IsDir() {
					continue
				}
				var infoErr error
				info, infoErr = entry.Info()
				if infoErr != nil {
					continue
				}
				isDir = false
			}
		} else {
			isDir = entry.IsDir()
			if !isDir {
				var infoErr error
				info, infoErr = entry.Info()
				if infoErr != nil {
					continue
				}
			}
		}

		if isDir {
			dx.dirsTotal.Add(1)
			child := Dir{
				dirname: fullPath,
				relDir:  relPath,
				depth:   dir.depth + 1,
			}
			if !dx.depthIsOk(child) {
				continue
			}
			if dx.FollowLinks {
				if info == nil {
					var statErr error
					info, statErr = os.Stat(fullPath)
					if statErr != nil {
						continue
					}
				}
				if !dx.markVisited(info) {
					continue
				}
			}
			dx.dirsQueued.Add(1)
			dx.fileWg.Add(1)
			go dx.oneDir(child)
			continue
		}

		f := fileFromInfo(relPath, name, info)
		dx.filesFound.Add(1)
		dx.bytesFound.Add(f.size)
		dx.fileChan <- f
	}
}

func (dx *DirX) depthIsOk(child Dir) bool {
	if dx.MaxDepth > 0 {
		return child.depth < dx.MaxDepth
	}
	return dx.Recurse
}

func isHiddenName(name string) bool {
	return name != "." && name != ".." && strings.HasPrefix(name, ".")
}

func isHiddenPath(p string) bool {
	cleaned := filepath.Clean(p)
	for _, part := range strings.Split(cleaned, string(filepath.Separator)) {
		if isHiddenName(part) {
			return true
		}
	}
	return false
}
