// Dirx utility gathers folder information by extension and/or Unix metadata.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	dirx "github.com/scottkirkwood/dirx"
)

var (
	followFlag         = flag.Bool("l", false, "Follow symlinks")
	skipHiddenFlag     = flag.Bool("h", true, "Skip hidden files and directories")
	showHiddenFlag     = flag.Bool("a", false, "Include hidden files and directories (overrides -h)")
	recurseFlag        = flag.Bool("r", false, "Recurse into subdirectories")
	bySizeFlag         = flag.Bool("s", false, "Sort by total size (default sorts by file count)")
	byExtFlag          = flag.Bool("e", false, "Sort alphabetically by extension/group key")
	maxDepthFlag       = flag.Int("maxdepth", 0, "Maximum depth (0 means infinite with -r, 1 is current directory)")
	showSingleNameFlag = flag.Bool("only", false, "Show relative file path if it is the only file in the group")
	noCommasFlag       = flag.Bool("numbers", false, "Numbers with no thousands separator")

	// dirm-inspired Unix metadata grouping & display flags
	groupModeFlag  = flag.Bool("m", false, "Group by Unix permission mode")
	groupOwnerFlag = flag.Bool("u", false, "Group by file owner")
	groupGroupFlag = flag.Bool("g", false, "Group by file group")
	groupBothFlag  = flag.Bool("b", false, "Group by both file owner and group")
	groupDateFlag  = flag.Bool("d", false, "Group by modification date (YYYY-MM-DD)")
	groupExtFlag   = flag.Bool("x", false, "Group by extension (default when no -m/-u/-g/-b/-d given; combine e.g. -m -x)")
	showAvgFlag    = flag.Bool("A", false, "Show average file size")
	showDateFlag   = flag.Bool("D", false, "Show newest modification date column")
	showFilesFlag  = flag.Bool("f", false, "Show sample filenames fitted to terminal width")
	wideFlag       = flag.Bool("w", false, "Wide multi-line listings (wrap instead of truncating at terminal width)")

	// Formatting, colors, and progress bar
	headerFlag   = flag.Bool("header", true, "Show column header row")
	totalsFlag   = flag.Bool("totals", true, "Show summary totals row")
	plainFlag    = flag.Bool("p", false, "Plain pipeable output (no header, totals, commas, colors, or progress)")
	colorFlag    = flag.String("color", "auto", "ANSI color mode: auto, always, never")
	progressFlag = flag.Bool("progress", true, "Show live progress bar on stderr")
	widthFlag    = flag.Int("width", 0, "Override terminal width in columns (0 = auto-detect)")
)

func main() {
	flag.Parse()

	// Swallow the "signal: broken pipe" message when piped to head, etc.
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGPIPE)

	dx := dirx.NewDirX()
	dx.SkipHidden = *skipHiddenFlag && !*showHiddenFlag
	dx.FollowLinks = *followFlag
	dx.ShowSingleName = *showSingleNameFlag
	dx.Recurse = *recurseFlag
	dx.MaxDepth = *maxDepthFlag
	dx.SortBySize = *bySizeFlag
	dx.SortByExt = *byExtFlag
	dx.NoCommas = *noCommasFlag

	dx.GroupMode = *groupModeFlag
	dx.GroupOwner = *groupOwnerFlag || *groupBothFlag
	dx.GroupGroup = *groupGroupFlag || *groupBothFlag
	dx.GroupDate = *groupDateFlag
	dx.GroupExt = *groupExtFlag

	dx.ShowAvg = *showAvgFlag
	dx.ShowDate = *showDateFlag
	dx.ShowFiles = *showFilesFlag
	dx.Wide = *wideFlag
	dx.ShowHeader = *headerFlag
	dx.ShowTotals = *totalsFlag
	dx.ColorMode = *colorFlag
	dx.ShowProgress = *progressFlag
	dx.TermWidth = *widthFlag

	if *plainFlag {
		dx.ShowHeader = false
		dx.ShowTotals = false
		dx.NoCommas = true
		dx.ColorMode = "never"
		dx.ShowProgress = false
	}

	fileInfo, err := os.Stdin.Stat()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error stating stdin: %v\n", err)
		os.Exit(1)
	}

	// Use directory traversal if stdin is a terminal, or if explicit path args were passed.
	if fileInfo.Mode()&os.ModeCharDevice != 0 || flag.NArg() > 0 {
		roots := flag.Args()
		if len(roots) == 0 {
			roots = []string{"."}
		}
		if err := dx.GoPaths(roots); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	} else {
		scanner := bufio.NewScanner(os.Stdin)
		if err := dx.Scan(scanner); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}

	dx.Sort()
	dx.Print()
}
