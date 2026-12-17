![Go Test](https://github.com/scottkirkwood/dirx/actions/workflows/go.yml/badge.svg)

# dirx
Directory by Extension (and Unix Metadata)

`dirx` summarizes files in one or more directories (or piped from `stdin`) grouped by filename extension and/or Unix metadata (`dirm` style: permissions, owner, group, modification date).

## Features
- **Extension grouping** (default), automatically merging related extensions (e.g. `.jpg`, `.jpeg`, `.JPG`).
- **Unix metadata grouping** (`dirm`-compatible flags):
  - `-m` permission mode (`-rwxr-xr-x`)
  - `-u` owner, `-g` group, `-b` both owner & group
  - `-d` modification date (`YYYY-MM-DD`)
  - `-x` combine extension grouping with metadata flags (e.g. `dirx -m -x`)
- **Terminal-aware formatting**: auto-detects terminal width to fit or truncate sample filenames (`-f`) and long extension lists, or wraps across lines with `-w`.
- **ANSI colors & live progress bar**: color-coded permissions, extensions, and byte sizes, plus a live `stderr` progress bar during longer scans (both automatically disabled when piped).

## Usage
```bash
dirx -r                  # Recursive summary by extension
dirx -r -s -A            # Sort by size and show average file size
dirx -m                  # Group by Unix permissions with sample filenames
dirx -m -x -r            # Group by permissions + extension recursively
dirx -b -d               # Group by owner, group, and modification date
find . -type f | dirx    # Summarize piped file paths
```

## Install
```bash
./install.sh
```
